// Package skillsync distributes Git-backed skills as independent, versioned
// snapshots. Bot edits use isolated drafts and explicit base-commit checks.
package skillsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/builder/gitclient"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
)

var ErrBusy = apperrors.ErrSkillSyncBusy

type service struct {
	git        gitclient.Client
	root       string
	load       func() (config.SkillGitSource, error)
	mu         sync.Mutex
	pushMu     sync.Mutex
	status     dto.SkillSyncStatus
	lastConfig config.SkillGitSource
	stopped    bool
	syncCancel context.CancelFunc
	syncDone   chan struct{}
}

var _ component.SkillSync = (*service)(nil)

// New restores the last published snapshot even when automatic sync is disabled
// or the remote is offline. An invalid state is reported instead of replaced.
func New(root string, load func() (config.SkillGitSource, error)) (component.SkillSync, error) {
	return NewWithGitClient(root, load, gitclient.NewClient())
}

// NewWithGitClient restores a service with an injected Git client.
func NewWithGitClient(root string, load func() (config.SkillGitSource, error), git gitclient.Client) (component.SkillSync, error) {
	if git == nil {
		return nil, errors.New("git client is required")
	}
	if load == nil {
		return nil, errors.New("skill source config loader is required")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	s := &service{root: root, load: load, git: git}
	b, err := os.ReadFile(s.statePath())
	if err == nil {
		var snapshot dto.SkillSnapshot
		if err := json.Unmarshal(b, &snapshot); err != nil {
			return nil, fmt.Errorf("read skill snapshot: %w", err)
		}
		if !strings.HasPrefix(snapshot.Directory, "snapshot-") || filepath.Base(snapshot.Directory) != snapshot.Directory || !commitPattern.MatchString(snapshot.Commit) {
			return nil, errors.New("invalid skill snapshot state")
		}
		if err := validateTree(filepath.Join(s.cacheDir(), snapshot.Directory)); err != nil {
			return nil, fmt.Errorf("restore skill snapshot: %w", err)
		}
		s.status.Current = &snapshot
		s.status.Managed = true
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("read skill snapshot: %w", err)
	}
	return s, nil
}

func (s *service) cacheDir() string  { return filepath.Join(s.root, ".git-sync") }
func (s *service) statePath() string { return filepath.Join(s.cacheDir(), "current.json") }

func (s *service) Root() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status.Current != nil {
		return filepath.Join(s.cacheDir(), s.status.Current.Directory)
	}
	return s.root
}

func (s *service) Status() dto.SkillSyncStatus {
	s.mu.Lock()
	out := s.status
	out.SkillRoot = s.root
	if out.Current != nil {
		cp := *out.Current
		cp.URL = publicURL(cp.URL)
		out.Current = &cp
		out.SkillRoot = filepath.Join(s.cacheDir(), cp.Directory)
	}
	s.mu.Unlock()
	c, err := s.load()
	if err == nil {
		err = validateConfig(c, s.git)
	}
	if err != nil {
		out.ConfigError = err.Error()
	} else {
		c.URL = publicURL(c.URL)
		out.Config = c
	}
	return out
}

// Poll checks whether configuration or the remote snapshot needs synchronization.
// Cron owns the polling schedule; manual and scheduled operations share admission.
func (s *service) Poll(ctx context.Context) {
	c, err := s.load()
	if err != nil || validateConfig(c, s.git) != nil || !c.Enabled {
		return
	}
	s.mu.Lock()
	due := !s.status.Running && (c != s.lastConfig || s.status.LastAttempt == nil || time.Since(*s.status.LastAttempt) >= time.Duration(c.IntervalSeconds)*time.Second)
	s.mu.Unlock()
	if due {
		_ = s.Start(ctx)
	}
}

// Start returns after admission. Its context must be the server lifetime, not
// the HTTP request's context. The mutex excludes manual/timer overlap.
func (s *service) Start(ctx context.Context) error {
	c, err := s.load()
	if err != nil {
		return err
	}
	if err := validateConfig(c, s.git); err != nil {
		return err
	}
	if c.URL == "" {
		return errors.New("请先在 config.json 的 skill_git_source 中配置仓库地址")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.status.Running {
		s.mu.Unlock()
		return ErrBusy
	}
	if s.stopped {
		s.mu.Unlock()
		return context.Canceled
	}
	s.status.Running = true
	now := time.Now().UTC()
	s.status.LastAttempt = &now
	s.lastConfig = c
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	done := make(chan struct{})
	s.syncCancel, s.syncDone = cancel, done
	s.mu.Unlock()
	go func() {
		defer close(done)
		defer cancel()
		err := s.sync(ctx, c)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.status.Running = false
		s.status.LastError = ""
		if err != nil {
			s.status.LastError = err.Error()
		} else {
			now := time.Now().UTC()
			s.status.LastSuccess = &now
		}
	}()
	return nil
}

// Stop prevents new asynchronous syncs and joins an admitted manual or scheduled
// sync. Cron calls it when the application's skill polling worker exits.
func (s *service) Stop() {
	s.mu.Lock()
	s.stopped = true
	cancel, done := s.syncCancel, s.syncDone
	s.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

func (s *service) sync(ctx context.Context, c config.SkillGitSource) error {
	remote, err := s.git.Run(ctx, c.URL, c.TokenEnv, "", "ls-remote", "--exit-code", "--heads", c.URL, "refs/heads/"+c.Branch)
	if err != nil {
		return err
	}
	fields := strings.Fields(remote)
	if len(fields) != 2 || !commitPattern.MatchString(fields[0]) || fields[1] != "refs/heads/"+c.Branch {
		return errors.New("仓库没有返回指定分支的有效版本")
	}
	s.mu.Lock()
	current := s.status.Current
	s.mu.Unlock()
	if current != nil && current.URL == publicURL(c.URL) && current.Branch == c.Branch && current.Commit == fields[0] {
		return nil
	}
	if err := os.MkdirAll(s.cacheDir(), 0o700); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(s.cacheDir(), "snapshot-")
	if err != nil {
		return err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(dir)
		}
	}()
	if _, err := s.git.Run(ctx, c.URL, c.TokenEnv, "", "clone", "--depth=1", "--single-branch", "--no-checkout", "--branch", c.Branch, "--", c.URL, dir); err != nil {
		return err
	}
	commit, err := s.git.Run(ctx, c.URL, c.TokenEnv, dir, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	commit = strings.TrimSpace(commit)
	if !commitPattern.MatchString(commit) {
		return errors.New("invalid Git commit")
	}
	// Reject links/submodules before checking out any remote content.
	tree, err := s.git.Run(ctx, c.URL, c.TokenEnv, dir, "ls-tree", "-rz", "HEAD")
	if err != nil {
		return err
	}
	for _, entry := range strings.Split(tree, "\x00") {
		if entry == "" {
			continue
		}
		if !strings.HasPrefix(entry, "100644 blob ") && !strings.HasPrefix(entry, "100755 blob ") {
			return errors.New("Skill 仓库不支持符号链接或子模块")
		}
	}
	if _, err := s.git.Run(ctx, c.URL, c.TokenEnv, dir, "checkout", "--detach", "HEAD"); err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(dir, ".git")); err != nil {
		return err
	}
	if err := validateTree(dir); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	latest, err := s.load()
	if err != nil {
		return err
	}
	if latest != c {
		return errors.New("同步期间配置已变化，已保留当前版本，请重新同步")
	}
	snapshot := dto.SkillSnapshot{URL: publicURL(c.URL), Branch: c.Branch, Commit: commit, Directory: filepath.Base(dir)}
	b, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(s.cacheDir(), ".current-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(b)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	// Publish one small pointer, not a partially copied directory. Old snapshots
	// remain available for running sessions which captured their absolute paths.
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Rename(file.Name(), s.statePath()); err != nil {
		return err
	}
	s.status.Current = &snapshot
	s.status.Managed = true
	keep = true
	return nil
}
