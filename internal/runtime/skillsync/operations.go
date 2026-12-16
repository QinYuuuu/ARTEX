package skillsync

import (
	"context"
	"errors"
	"path/filepath"

	skillfiles "github.com/Autumn-27/artex/builder/file/skills"
	"github.com/Autumn-27/artex/builder/gitclient"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
)

type service struct {
	git   gitclient.Client
	root  string
	load  func() (dto.SkillGitSource, error)
	state Runtime
}

// Operations shares a single application's admission and published snapshot.
type Operations interface {
	Git
	Available() bool
	Poll(context.Context)
	Stop()
}

// Git is the per-run view. Tools cannot stop the application worker.
type Git interface {
	Root() string
	Status() dto.SkillSyncStatus
	Start(context.Context) error
	PushChanges(context.Context, dto.SkillChangeSet) (dto.SkillPushResult, error)
}

// LookupOperations borrows the registered worker.
func LookupOperations(cfg *config.Config) (Operations, error) {
	state, err := Get(cfg)
	if err != nil {
		return nil, err
	}

	return &service{root: state.Directory(), load: skillfiles.NewSourceConfig(cfg).Read, git: gitclient.NewClient(), state: state}, nil
}

func (s *service) Available() bool { return s.state.Available() }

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

// Start checks the caller before submission. The worker uses its application lifetime.
func (s *service) Start(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}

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

// Stop joins the shared operation before the polling lifecycle releases resources.
func (s *service) Stop() { s.state.Stop() }
