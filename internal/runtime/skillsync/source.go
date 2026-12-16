package skillsync

import (
	"context"
	"errors"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
)

type Runtime interface {
	Directory() string
	Available() bool
	Snapshot() dto.SkillSyncStatus
	Due(dto.SkillGitSource) bool
	Begin(dto.SkillGitSource) error
	BeginPush() (func(), error)
	Stop()
}

type source struct {
	ctx    context.Context
	root   string
	worker *Worker
}

func (s *source) Available() bool { return s.worker != nil }
func (s *source) Directory() string {
	if s.worker != nil {
		return s.worker.root
	}
	return s.root
}

func (s *source) Snapshot() dto.SkillSyncStatus {
	if s.worker == nil {
		return dto.SkillSyncStatus{}
	}
	return s.worker.state.Snapshot()
}

func (s *source) Due(c dto.SkillGitSource) bool { return s.worker != nil && s.worker.state.Due(c) }
func (s *source) Begin(c dto.SkillGitSource) error {
	if s.worker == nil {
		return errors.New("Skill Git 同步未初始化")
	}
	return s.worker.state.start(s.ctx, c, func(ctx context.Context) error { return s.worker.sync(ctx, c) })
}

func (s *source) BeginPush() (func(), error) {
	if s.worker == nil {
		return nil, errors.New("Skill Git 同步未初始化")
	}
	return s.worker.state.BeginPush()
}

func (s *source) Stop() {
	if s.worker != nil {
		s.worker.state.Stop()
	}
}

var sources sync.Map

// Bind shares one application context and worker between manual and scheduled syncs.
func Bind(cfg *config.Config, ctx context.Context, worker *Worker) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("skill runtime ID is required")
	}
	if ctx == nil {
		return nil, errors.New("skill application context is required")
	}
	id := cfg.RuntimeID
	owner := &source{ctx: ctx, root: cfg.SkillDir, worker: worker}
	if _, loaded := sources.LoadOrStore(id, owner); loaded {
		return nil, errors.New("skill runtime is already registered")
	}
	return func() {
		if sources.CompareAndDelete(id, owner) {
			owner.Stop()
		}
	}, nil
}

func Get(cfg *config.Config) (Runtime, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("skill runtime ID is required")
	}
	value, ok := sources.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("skill runtime is not initialized")
	}
	return value.(*source), nil
}
