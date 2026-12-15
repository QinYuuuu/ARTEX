package server

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/Autumn-27/artex/component/skillsync"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/Autumn-27/artex/server/startup"
)

// Server coordinates startup. The caller owns the lifetime and database pool.
type Server struct {
	*Runtime
	scheduler *taskruntime.Scheduler
}

func New(ctx context.Context, life *Lifetime, cfg *config.Config) (*Server, error) {
	if life == nil {
		return nil, fmt.Errorf("server lifetime is required")
	}
	pg := db.GetDB()
	if pg == nil {
		return nil, db.ErrDBUninitialized
	}
	s := &Server{Runtime: &Runtime{
		life: life, pg: pg, taskStore: db.NewTaskStoreWithDB(pg),
		models: llmruntime.Get(), registry: taskruntime.Get(),
	}}
	reviews := &llmruntime.ReviewModels{}
	if err := s.initRuntimeResources(cfg, reviews); err != nil {
		return nil, err
	}
	if err := s.startRuntime(ctx, cfg, reviews); err != nil {
		life.Shutdown(err)
		return nil, err
	}
	return s, nil
}

func (s *Server) startRuntime(ctx context.Context, cfg *config.Config, reviews *llmruntime.ReviewModels) error {
	syncer, err := skillsync.New(cfg)
	if err != nil {
		return fmt.Errorf("initialize skill sync: %w", err)
	}
	ctx, releaseContext, ok := s.life.users.Begin(ctx)
	if !ok {
		return fmt.Errorf("server resource owner is stopping")
	}
	// Shutdown must wait for startup even if cancellation races with binding.
	defer context.AfterFunc(ctx, releaseContext)
	b := &runtimeBindings{ctx: ctx, skills: syncer}
	if err := b.bind(s); err != nil {
		return fmt.Errorf("initialize runtime bindings: %w", err)
	}
	ctx = b.ctx
	if err := b.maintenance.Recover(ctx); err != nil {
		slog.Warn("recover side requests", "error", err)
	}
	workers := &s.life.cron
	if s.pg != nil {
		workers.StartSideSnapshots(ctx, b.maintenance.Flush)
	}
	s.models.ApplyRetryPolicy()
	if s.pg != nil {
		workers.StartSkillSync(ctx, syncer)
		startup.SeedBuiltins(s.pg)
		workers.StartEvidenceGC(ctx, b.evidence)
		startup.SeedInterpreter()
		workers.StartServices(ctx, s.runtimeConfig, s.scheduler.Reconcile)
	}
	b.agents.RestoreOnStartup()
	if err := taskruntime.RestoreOnStartup(s.runtimeConfig); err != nil {
		return fmt.Errorf("restore task runtimes: %w", err)
	}
	workers.StartInitialReconcile(ctx, s.scheduler.Reconcile)
	if s.pg != nil {
		workers.StartTaskArchiveWorker(ctx, s.dir, s.runtimeConfig)
	}
	reviews.Connect(s.models)
	return nil
}

// WorkerCount reports the live worker setting used by the task scheduler.
func (s *Server) WorkerCount() int {
	return s.scheduler.Settings.Workers()
}
