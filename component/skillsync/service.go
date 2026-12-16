// Package skillsync distributes Git-backed skills as independent, versioned
// snapshots. Bot edits use isolated drafts and explicit base-commit checks.
package skillsync

import (
	"context"
	"errors"
	"path/filepath"

	skillfiles "github.com/Autumn-27/artex/builder/file/skills"
	"github.com/Autumn-27/artex/builder/gitclient"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	skillsyncruntime "github.com/Autumn-27/artex/internal/runtime/skillsync"
)

var ErrBusy = apperrors.ErrSkillSyncBusy

type service struct {
	git   gitclient.Client
	root  string
	load  func() (dto.SkillGitSource, error)
	state skillsyncruntime.Runtime
}

var _ component.SkillSync = (*service)(nil)

// New borrows the one worker registered for this application.
func New(cfg *config.Config) (component.SkillSync, error) {
	s, err := lookup(cfg)
	if err != nil {
		return nil, err
	}
	return s, nil
}

func lookup(cfg *config.Config) (*service, error) {
	state, err := skillsyncruntime.Get(cfg)
	if err != nil {
		return nil, err
	}
	return &service{root: state.Directory(), load: skillfiles.NewSourceConfig(cfg).Read, git: gitclient.NewClient(), state: state}, nil
}

// The management API also supports local-only applications without a worker.
type source struct{ *service }

func NewSource(cfg *config.Config) (component.SkillSource, error) {
	s, err := lookup(cfg)
	if err != nil {
		return nil, err
	}
	return source{s}, nil
}

func (s source) Status() (dto.SkillSyncStatus, bool) {
	if !s.state.Available() {
		return dto.SkillSyncStatus{}, false
	}
	return s.service.Status(), true
}

func (s source) Start() error { return s.submit() }

func (s *service) cacheDir() string { return filepath.Join(s.root, ".git-sync") }

func (s *service) Root() string {
	if current := s.state.Snapshot().Current; current != nil {
		return filepath.Join(s.cacheDir(), current.Directory)
	}
	return s.root
}

func (s *service) Status() dto.SkillSyncStatus {
	out := s.state.Snapshot()
	out.SkillRoot = s.root
	if out.Current != nil {
		out.Current.URL = gitclient.PublicURL(out.Current.URL)
		out.SkillRoot = filepath.Join(s.cacheDir(), out.Current.Directory)
	}
	c, err := s.load()
	if err == nil {
		err = validateConfig(c, s.git)
	}
	if err != nil {
		out.ConfigError = err.Error()
	} else {
		c.URL = gitclient.PublicURL(c.URL)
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
	if s.state.Due(c) {
		_ = s.Start(ctx)
	}
}

// Start checks the caller before submission. The worker uses its application lifetime.
func (s *service) Start(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.submit()
}

func (s *service) submit() error {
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
	return s.state.Begin(c)
}

// Stop joins the shared operation before the polling lifecycle releases resources.
func (s *service) Stop() { s.state.Stop() }
