package skillsync

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/builder/gitclient"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
)

// Tests supply configuration without changing the production constructor.
func newWithConfig(root string, load func() (config.SkillGitSource, error)) (component.SkillSync, error) {
	return newService(root, load, gitclient.NewClient())
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func put(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

const skillDoc = "---\nname: example\ndescription: Format a local document\n---\n"

func repoFixture(t *testing.T) (string, string, http.Handler) {
	t.Helper()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	work := filepath.Join(base, "work")
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, base, "init", "--bare", "remote.git")
	runGit(t, work, "init", "-b", "main")
	put(t, filepath.Join(work, "example", "SKILL.md"), skillDoc+"Version one.\n")
	runGit(t, work, "add", ".")
	runGit(t, work, "commit", "-m", "one")
	runGit(t, work, "remote", "add", "origin", filepath.Join(base, "remote.git"))
	runGit(t, work, "push", "origin", "main")
	return base, work, &cgi.Handler{Path: gitPath, Args: []string{"http-backend"}, Dir: base, Env: []string{"GIT_PROJECT_ROOT=" + base, "GIT_HTTP_EXPORT_ALL=1"}}
}

type sourceConfig struct {
	mu    sync.Mutex
	value config.SkillGitSource
}

func (c *sourceConfig) load() (config.SkillGitSource, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.value, nil
}
func (c *sourceConfig) set(value config.SkillGitSource) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.value = value
}

func waitSync(t *testing.T, s component.SkillSync) dto.SkillSyncStatus {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		status := s.Status()
		if !status.Running {
			return status
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("sync did not finish")
	return dto.SkillSyncStatus{}
}

func TestSyncWithoutBundledSkills(t *testing.T) {
	_, _, handler := repoFixture(t)
	remote := httptest.NewServer(handler)
	defer remote.Close()
	c := config.SkillGitSource{URL: remote.URL + "/remote.git", Branch: "main", IntervalSeconds: 60, Enabled: true}
	root := filepath.Join(t.TempDir(), "skills") // No built-in files or directory.
	s, err := newWithConfig(root, func() (config.SkillGitSource, error) { return c, nil })
	if err != nil {
		t.Fatal(err)
	}
	if s.Status().Current != nil {
		t.Fatal("new installation already has a snapshot")
	}
	if err := s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	status := waitSync(t, s)
	if status.LastError != "" || status.Current == nil || !status.Managed {
		t.Fatalf("first sync failed: %+v", status)
	}
	if _, err := os.Stat(filepath.Join(s.Root(), "example", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	// Restart while offline uses the persisted snapshot without contacting Git.
	remote.Close()
	restored, err := newWithConfig(root, func() (config.SkillGitSource, error) { return c, nil })
	if err != nil {
		t.Fatal(err)
	}
	if restored.Root() != s.Root() || restored.Status().Current.Commit != status.Current.Commit {
		t.Fatal("restart lost the previously synchronized skills")
	}
}

func TestSyncSnapshotsLifecycle(t *testing.T) {
	_, work, handler := repoFixture(t)
	remote := httptest.NewServer(handler)
	defer remote.Close()
	c := &sourceConfig{value: config.SkillGitSource{URL: remote.URL + "/remote.git", Branch: "main", IntervalSeconds: 60}}
	root := t.TempDir()
	put(t, filepath.Join(root, "local", "SKILL.md"), "original local skill")
	s, err := newWithConfig(root, c.load)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	status := waitSync(t, s)
	if status.LastError != "" || !status.Managed || status.Current.Commit != runGit(t, work, "rev-parse", "HEAD") {
		t.Fatalf("first sync: %+v", status)
	}
	firstRoot := s.Root()
	if _, err := os.Stat(filepath.Join(firstRoot, ".git")); !os.IsNotExist(err) {
		t.Fatal("snapshot retained git metadata")
	}
	if b, _ := os.ReadFile(filepath.Join(root, "local", "SKILL.md")); string(b) != "original local skill" {
		t.Fatal("local skills overwritten")
	}
	put(t, filepath.Join(work, "example", "SKILL.md"), skillDoc+"Version two.\n")
	runGit(t, work, "commit", "-am", "two")
	runGit(t, work, "push", "origin", "main")
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	status = waitSync(t, s)
	if status.LastError != "" || s.Root() == firstRoot {
		t.Fatalf("second sync: %+v", status)
	}
	if b, _ := os.ReadFile(filepath.Join(firstRoot, "example", "SKILL.md")); !strings.Contains(string(b), "Version one") {
		t.Fatal("running session snapshot changed")
	}
	secondRoot := s.Root()
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if status = waitSync(t, s); status.LastError != "" || s.Root() != secondRoot {
		t.Fatal("unchanged commit recreated snapshot")
	}
	restored, err := newWithConfig(root, c.load)
	if err != nil || restored.Root() != secondRoot {
		t.Fatalf("restore: %v", err)
	}
	// A malformed update never replaces the last known-good snapshot.
	put(t, filepath.Join(work, "example", "SKILL.md"), "   \n")
	runGit(t, work, "commit", "-am", "bad")
	runGit(t, work, "push", "origin", "main")
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if status = waitSync(t, s); status.LastError == "" || s.Root() != secondRoot {
		t.Fatalf("invalid update published: %+v", status)
	}
	value, _ := c.load()
	value.Branch = "missing"
	c.set(value)
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if status = waitSync(t, s); status.LastError == "" || s.Root() != secondRoot {
		t.Fatal("missing branch discarded snapshot")
	}
	value.URL = ""
	c.set(value)
	if s.Root() != secondRoot {
		t.Fatal("disabling source discarded snapshot")
	}
}

func TestConcurrentSyncAndConfigChange(t *testing.T) {
	_, _, handler := repoFixture(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(entered); <-release })
		handler.ServeHTTP(w, r)
	}))
	defer remote.Close()
	var released sync.Once
	defer released.Do(func() { close(release) })
	c := &sourceConfig{value: config.SkillGitSource{URL: remote.URL + "/remote.git", Branch: "main", IntervalSeconds: 60}}
	root := t.TempDir()
	s, err := newWithConfig(root, c.load)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("request not started")
	}
	if err := s.Start(t.Context()); !errors.Is(err, ErrBusy) {
		t.Fatalf("second sync: %v", err)
	}
	v, _ := c.load()
	v.Branch = "other"
	c.set(v)
	released.Do(func() { close(release) })
	status := waitSync(t, s)
	if status.Managed || status.LastError == "" || s.Root() != root {
		t.Fatalf("stale config published: %+v", status)
	}
}

func TestGitTokenAndCancellation(t *testing.T) {
	_, _, handler := repoFixture(t)
	t.Setenv("ARTEX_TEST_SKILL_TOKEN", "fixture-secret")
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-secret" {
			http.Error(w, "unauthorized", 401)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer remote.Close()
	c := config.SkillGitSource{URL: remote.URL + "/remote.git", Branch: "main", IntervalSeconds: 60, TokenEnv: "ARTEX_TEST_SKILL_TOKEN"}
	s, err := newWithConfig(t.TempDir(), func() (config.SkillGitSource, error) { return c, nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if status := waitSync(t, s); status.LastError != "" {
		t.Fatal(status.LastError)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.Start(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}

func TestValidateConfigAndTree(t *testing.T) {
	base := config.SkillGitSource{URL: "https://example.invalid/skills.git", Branch: "main", IntervalSeconds: 60}
	for _, raw := range []string{"file:///tmp/repo", "ssh://example.invalid/repo", "https://admin@example.invalid/repo", "https://admin:@example.invalid/repo", "https://:secret@example.invalid/repo", "https://ad%3Amin:secret@example.invalid/repo", "https://admin:sec%0Aret@example.invalid/repo", "https://admin:sec%00ret@example.invalid/repo", "https://example.invalid/repo?token=secret", "ext::command"} {
		c := base
		c.URL = raw
		if validateConfig(c, gitclient.NewClient()) == nil {
			t.Errorf("accepted URL %q", raw)
		}
	}
	for _, branch := range []string{"--upload-pack=x", "main..other", "main.lock", "a//b", "a/.hidden"} {
		c := base
		c.Branch = branch
		if validateConfig(c, gitclient.NewClient()) == nil {
			t.Errorf("accepted branch %q", branch)
		}
	}
	root := t.TempDir()
	put(t, filepath.Join(root, "example", "SKILL.md"), skillDoc+"Read a document.\n")
	if err := validateTree(root); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(root, "legacy", "SKILL.md"), "---\n\n## name: legacy\ndescription: Historical skill format\n\n# Read a document\n")
	if err := validateTree(root); err != nil {
		t.Fatalf("legacy skill rejected: %v", err)
	}
	if err := os.Symlink("/tmp", filepath.Join(root, "example", "link")); err != nil {
		t.Fatal(err)
	}
	if validateTree(root) == nil {
		t.Fatal("accepted symlink")
	}
	if validateTree(t.TempDir()) == nil {
		t.Fatal("accepted empty repository")
	}
}

func TestAutomaticPollingUsesConfigAndInterval(t *testing.T) {
	_, _, handler := repoFixture(t)
	remote := httptest.NewServer(handler)
	defer remote.Close()
	c := &sourceConfig{value: config.SkillGitSource{URL: remote.URL + "/remote.git", Branch: "main", IntervalSeconds: 60}}
	created, err := newWithConfig(t.TempDir(), c.load)
	if err != nil {
		t.Fatal(err)
	}
	s := created.(*service)
	s.Poll(t.Context())
	if s.Status().LastAttempt != nil {
		t.Fatal("disabled source started automatically")
	}
	v, _ := c.load()
	v.Enabled = true
	c.set(v)
	s.Poll(t.Context())
	status := waitSync(t, s)
	if !status.Managed || status.LastError != "" {
		t.Fatalf("automatic sync: %+v", status)
	}
	s.Poll(t.Context())
	if !s.Status().LastAttempt.Equal(*status.LastAttempt) {
		t.Fatal("interval ignored")
	}
	v.Branch = "missing"
	c.set(v)
	s.Poll(t.Context())
	if status := waitSync(t, s); status.LastError == "" || !status.Managed {
		t.Fatalf("changed config not retried: %+v", status)
	}
}

func TestURLCredentialsSyncPushAndRedaction(t *testing.T) {
	base, work, handler := repoFixture(t)
	runGit(t, base, "--git-dir=remote.git", "config", "http.receivepack", "true")
	const password = "fixture@secret:/?#%"
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "admin" || pass != password {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer remote.Close()
	cleanURL := remote.URL + "/remote.git"
	u, err := url.Parse(cleanURL)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword("admin", password)
	// URL authentication takes precedence over optional legacy env settings.
	t.Setenv("ARTEX_TEST_UNUSED_READ", "")
	t.Setenv("ARTEX_TEST_UNUSED_WRITE", "")
	c := &sourceConfig{value: config.SkillGitSource{URL: u.String(), Branch: "main", IntervalSeconds: 60, PushEnabled: true, TokenEnv: "ARTEX_TEST_UNUSED_READ", PushTokenEnv: "ARTEX_TEST_UNUSED_WRITE"}}
	root := t.TempDir()
	s, err := newWithConfig(root, c.load)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	status := waitSync(t, s)
	if status.LastError != "" || status.Current == nil {
		t.Fatalf("authenticated sync failed: %s", status.LastError)
	}
	if status.Config.URL != cleanURL || status.Current.URL != cleanURL {
		t.Fatal("status URLs were not stripped of credentials")
	}
	checkRedacted := func(data []byte) {
		t.Helper()
		for _, secret := range []string{password, u.User.String(), base64.StdEncoding.EncodeToString([]byte("admin:" + password))} {
			if strings.Contains(string(data), secret) {
				t.Fatal("credential escaped into public or persisted data")
			}
		}
	}
	data, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	checkRedacted(data)
	// Normalized provenance also avoids cloning again on an unchanged commit.
	oldRoot := s.Root()
	if err := s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if status := waitSync(t, s); status.LastError != "" || s.Root() != oldRoot {
		t.Fatal("unchanged source did not reuse the snapshot")
	}
	result, err := s.PushChanges(t.Context(), skillChange(runGit(t, work, "rev-parse", "HEAD"), "Authenticated with admin URL."))
	if err != nil || !result.Published {
		t.Fatalf("authenticated push failed: %v", err)
	}
	for _, file := range []string{filepath.Join(root, ".git-sync", "current.json"), filepath.Join(result.DraftPath, "repo", ".git", "config"), filepath.Join(result.DraftPath, "result.json")} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		checkRedacted(data)
	}
	if origin := runGit(t, filepath.Join(result.DraftPath, "repo"), "remote", "get-url", "origin"); origin != cleanURL {
		t.Fatal("Git persisted a credential-bearing origin")
	}
	u.User = url.UserPassword("admin", "wrong-fixture-secret")
	v, _ := c.load()
	v.URL = u.String()
	c.set(v)
	if err := s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	failed := waitSync(t, s)
	if failed.LastError == "" || strings.Contains(failed.LastError, "wrong-fixture-secret") || s.Root() != oldRoot {
		t.Fatal("authentication failure exposed credentials or replaced the snapshot")
	}
}
