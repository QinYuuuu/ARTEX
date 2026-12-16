package startup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	"github.com/Autumn-27/artex/internal/runtime/skillsync"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// Reconciler submits a task scheduling pass to the application's worker group.
type Reconciler interface {
	Reconcile(context.Context, func()) bool
}

// Initialize claims the runtime resources. The caller must defer Finish until
// all startup steps have returned, even if binding or recovery fails.
func (life *Resources) Initialize(ctx context.Context, cfg *config.Config) (*Setup, error) {
	pg := db.GetDB()
	if pg == nil {
		return nil, db.ErrDBUninitialized
	}
	ctx, finish, ok := life.userGroup().Begin(ctx)
	if !ok {
		return nil, errors.New("server resource owner is stopping")
	}
	s := &Setup{
		life: life, pg: pg,
		taskStore: db.NewTaskStoreWithDB(pg), settingsStore: db.NewSettingsStoreWithDB(pg),
		nodeStore: db.NewExplorationNodeStoreWithDB(pg), edgeStore: db.NewExplorationEdgeStoreWithDB(pg),
		models: llmruntime.Get(), registry: taskruntime.Get(),
		ctx: ctx, finish: finish,
	}
	if err := s.initRuntimeResources(cfg); err != nil {
		finish()
		return nil, err
	}
	return s, nil
}

// Finish keeps the application context live after startup. If shutdown raced
// with initialization, release the reservation only now that startup is done.
func (s *Setup) Finish() {
	context.AfterFunc(s.ctx, s.finish)
}

// Jobs exposes only the operations needed to schedule background work.
// None of the callbacks retains the startup assembly.
type Jobs struct {
	Context   context.Context
	Skills    component.SkillSync
	Flush     func()
	Evidence  component.FindingEvidence
	Reconcile func()
	Dir       string
}

// Bind restores settings after listener registration, then publishes the
// business runtimes before any scheduled job can use them.
func (s *Setup) Bind(cfg *config.Config, jobs Reconciler) (Jobs, error) {
	RestoreProxy(s.runtimeConfig, s.proxy)
	syncer, err := skillsync.New(cfg)
	if err != nil {
		return Jobs{}, fmt.Errorf("initialize skill sync: %w", err)
	}
	b := &runtimeBindings{ctx: s.ctx, skillWorker: syncer, jobs: jobs}
	if err := b.bind(s); err != nil {
		return Jobs{}, fmt.Errorf("initialize runtime bindings: %w", err)
	}
	s.agents = b.agents
	if err := b.side.Recover(b.ctx); err != nil {
		slog.Warn("recover side requests", "error", err)
	}
	return Jobs{
		Context: b.ctx, Skills: b.skills, Flush: b.side.Flush,
		Evidence: b.evidence, Reconcile: s.scheduler.ReconcileNow, Dir: s.dir,
	}, nil
}

func (s *Setup) ApplyRetryPolicy() { s.models.ApplyRetryPolicy() }

func (s *Setup) SeedBuiltins() { SeedBuiltins(s.pg) }

func (s *Setup) RestoreTasks() error {
	s.agents.RestoreOnStartup()
	if err := taskruntime.RestoreOnStartup(s.runtimeConfig); err != nil {
		return fmt.Errorf("restore task runtimes: %w", err)
	}
	return nil
}

func (s *Setup) ConnectReviews() { s.intercepts.ConnectReviews(s.models) }

func (s *Setup) WorkerCount() int { return s.scheduler.WorkerCount() }
