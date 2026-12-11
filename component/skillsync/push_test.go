package skillsync

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
)

func textPointer(s string) *string { return &s }
func skillChange(base, body string) dto.SkillChangeSet {
	return dto.SkillChangeSet{BaseCommit: base, Message: "Update document formatting", Files: []dto.SkillFileChange{{Path: "example/SKILL.md", Content: textPointer(skillDoc + body + "\n")}}}
}

func TestPushChangesMainAndConflicts(t *testing.T) {
	base, work, handler := repoFixture(t)
	runGit(t, base, "--git-dir=remote.git", "config", "http.receivepack", "true")
	remote := httptest.NewServer(handler)
	defer remote.Close()
	c := &sourceConfig{value: config.SkillGitSource{URL: remote.URL + "/remote.git", Branch: "main", IntervalSeconds: 60, PushEnabled: true}}
	s, err := newWithConfig(t.TempDir(), c.load)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if status := waitSync(t, s); status.LastError != "" {
		t.Fatal(status.LastError)
	}
	oldRoot := s.Root()
	baseCommit := runGit(t, work, "rev-parse", "HEAD")
	change := skillChange(baseCommit, "Version two.")
	result, err := s.PushChanges(t.Context(), change)
	if err != nil || !result.Published || result.Conflict {
		t.Fatalf("push=%+v err=%v", result, err)
	}
	if head := runGit(t, base, "--git-dir=remote.git", "rev-parse", "main"); head != result.Commit {
		t.Fatalf("head=%s result=%+v", head, result)
	}
	if parent := runGit(t, base, "--git-dir=remote.git", "rev-parse", "main^"); parent != baseCommit {
		t.Fatal("push was not a direct child of the expected base")
	}
	if s.Root() != oldRoot {
		t.Fatal("push mutated active snapshot")
	}
	if b, _ := os.ReadFile(filepath.Join(oldRoot, "example", "SKILL.md")); !strings.Contains(string(b), "Version one") {
		t.Fatal("old snapshot changed")
	}
	stale, err := s.PushChanges(t.Context(), skillChange(baseCommit, "Stale change."))
	if !errors.Is(err, ErrConflict) || !stale.Conflict || stale.Published || stale.RemoteCommit != result.Commit {
		t.Fatalf("stale=%+v err=%v", stale, err)
	}
	if _, err := os.Stat(filepath.Join(stale.DraftPath, "request.json")); err != nil {
		t.Fatal("conflicting edits were lost")
	}
	change.BaseCommit = result.Commit
	if unchanged, err := s.PushChanges(t.Context(), change); err == nil || unchanged.Published {
		t.Fatal("no-op created a commit")
	}
	if err := s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if status := waitSync(t, s); status.LastError != "" || status.Current.Commit != result.Commit {
		t.Fatalf("new snapshot=%+v", status)
	}
	v, _ := c.load()
	v.PushEnabled = false
	c.set(v)
	if _, err := s.PushChanges(t.Context(), skillChange(result.Commit, "Disabled.")); err == nil {
		t.Fatal("push switch ignored")
	}
}

func TestTwoInstancesPushMainConcurrently(t *testing.T) {
	base, work, handler := repoFixture(t)
	runGit(t, base, "--git-dir=remote.git", "config", "http.receivepack", "true")
	ready := make(chan struct{})
	release := make(chan struct{})
	var count atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/git-receive-pack") {
			if count.Add(1) == 2 {
				close(ready)
			}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		handler.ServeHTTP(w, r)
	}))
	defer remote.Close()
	var once sync.Once
	defer once.Do(func() { close(release) })
	c := config.SkillGitSource{URL: remote.URL + "/remote.git", Branch: "main", IntervalSeconds: 60, PushEnabled: true}
	type outcome struct {
		result dto.SkillPushResult
		err    error
	}
	out := make(chan outcome, 2)
	baseCommit := runGit(t, work, "rev-parse", "HEAD")
	for _, body := range []string{"Instance one.", "Instance two."} {
		s, err := newWithConfig(t.TempDir(), func() (config.SkillGitSource, error) { return c, nil })
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			result, err := s.PushChanges(t.Context(), skillChange(baseCommit, body))
			out <- outcome{result, err}
		}()
	}
	select {
	case <-ready:
	case <-time.After(10 * time.Second):
		t.Fatal("both pushes did not reach receive-pack")
	}
	once.Do(func() { close(release) })
	wins, conflicts := 0, 0
	for range 2 {
		select {
		case result := <-out:
			if result.err == nil && result.result.Published {
				wins++
			} else if errors.Is(result.err, ErrConflict) && result.result.Conflict {
				conflicts++
				if _, err := os.Stat(filepath.Join(result.result.DraftPath, "request.json")); err != nil {
					t.Fatal("losing draft missing")
				}
			} else {
				t.Fatalf("unexpected outcome: %+v", result)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("push did not finish")
		}
	}
	if wins != 1 || conflicts != 1 {
		t.Fatalf("wins=%d conflicts=%d", wins, conflicts)
	}
	if parent := runGit(t, base, "--git-dir=remote.git", "rev-parse", "main^"); parent != baseCommit {
		t.Fatal("main history overwritten")
	}
}

func TestPushConfigChangesAndWriteToken(t *testing.T) {
	base, work, handler := repoFixture(t)
	runGit(t, base, "--git-dir=remote.git", "config", "http.receivepack", "true")
	t.Setenv("ARTEX_TEST_PUSH_TOKEN", "write-fixture")
	var writes atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer write-fixture" {
			http.Error(w, "unauthorized", 401)
			return
		}
		if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/git-receive-pack") {
			writes.Add(1)
		}
		handler.ServeHTTP(w, r)
	}))
	defer remote.Close()
	c := config.SkillGitSource{URL: remote.URL + "/remote.git", Branch: "main", IntervalSeconds: 60, PushEnabled: true, PushTokenEnv: "ARTEX_TEST_PUSH_TOKEN"}
	var loads int
	s, err := newWithConfig(t.TempDir(), func() (config.SkillGitSource, error) {
		loads++
		v := c
		if loads > 1 {
			v.PushEnabled = false
		}
		return v, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.PushChanges(t.Context(), skillChange(runGit(t, work, "rev-parse", "HEAD"), "New content."))
	if err == nil || result.Published || writes.Load() != 0 {
		t.Fatalf("changed config was ignored: %+v %v", result, err)
	}
	if result.Commit == "" {
		t.Fatal("draft did not authenticate with write token")
	}
	b, err := os.ReadFile(filepath.Join(result.DraftPath, "repo", ".git", "config"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "write-fixture") {
		t.Fatal("credential persisted in git config")
	}
	// With stable configuration the same write credential authenticates the
	// receive-pack request, not just the read/clone requests above.
	stable, err := newWithConfig(t.TempDir(), func() (config.SkillGitSource, error) { return c, nil })
	if err != nil {
		t.Fatal(err)
	}
	pushed, err := stable.PushChanges(t.Context(), skillChange(runGit(t, work, "rev-parse", "HEAD"), "Authenticated update."))
	if err != nil || !pushed.Published || writes.Load() != 1 {
		t.Fatalf("authenticated push: %+v %v", pushed, err)
	}
	t.Setenv("ARTEX_TEST_PUSH_TOKEN", "")
	if _, err := stable.PushChanges(t.Context(), skillChange(pushed.Commit, "Missing credential.")); err == nil {
		t.Fatal("missing push token accepted")
	}
}

func TestValidateChanges(t *testing.T) {
	base := strings.Repeat("a", 40)
	for _, p := range []string{"../file", "/absolute", "a/../../file", "a/.git/config", "a/.gitmodules", "README.md", "a\\file", "a/file\n", "a//file", ".git-sync/file", "a/file:stream"} {
		change := skillChange(base, "x")
		change.Files[0].Path = p
		if validateChanges(change) == nil {
			t.Errorf("accepted path %q", p)
		}
	}
	change := skillChange(base, "x")
	change.Files = append(change.Files, change.Files[0])
	if validateChanges(change) == nil {
		t.Fatal("duplicate paths accepted")
	}
	change = skillChange(base, "x")
	change.Files[0].Delete = true
	if validateChanges(change) == nil {
		t.Fatal("delete with content accepted")
	}
	change.Files[0].Content = nil
	if err := validateChanges(change); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c := config.SkillGitSource{URL: "https://example.invalid/repo.git", Branch: "main", IntervalSeconds: 60, PushEnabled: true}
	s, err := newWithConfig(t.TempDir(), func() (config.SkillGitSource, error) { return c, nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PushChanges(ctx, skillChange(base, "x")); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel=%v", err)
	}
}
