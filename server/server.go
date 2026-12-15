package server

import (
	"context"
	"fmt"
	"log"
	"log/slog"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component/siderequest"
	"github.com/Autumn-27/artex/component/skillsync"
	toolcomponent "github.com/Autumn-27/artex/component/tool"
	triggercomponent "github.com/Autumn-27/artex/component/trigger"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/Autumn-27/artex/server/startup"
)

// Server owns application startup and runtime bindings. Task admission and
// lifecycle coordination use the shared runtime.
type Server struct {
	*Runtime
	*TaskCoordinator
}

func New(ctx context.Context, life *Lifetime, cfg *config.Config) (*Server, error) {
	if life == nil {
		return nil, fmt.Errorf("server lifetime is required")
	}
	// Check readiness before initializing any process-wide runtime with this pool.
	pg := db.GetDB()
	if pg == nil {
		return nil, db.ErrDBUninitialized
	}
	s := &Server{Runtime: &Runtime{
		life:      life,
		pg:        pg,
		assets:    db.NewAssetStoreWithDB(pg),
		taskStore: db.NewTaskStoreWithDB(pg),
		models:    llmruntime.Get(),
		registry:  taskruntime.Get(),
	}}
	s.TaskCoordinator = &TaskCoordinator{Runtime: s.Runtime}
	// Publish the application runtime resources once, before any component
	// binding observes them. Failure leaves the shared database open.
	if err := s.initRuntimeResources(cfg); err != nil {
		return nil, err
	}
	if err := s.startRuntime(ctx, cfg); err != nil {
		return nil, err
	}
	return s, nil
}

// startRuntime publishes component bindings and starts application workers on
// a Server whose process resources are already initialized. Tests build the
// same runtime from an isolated data plane without duplicating startup logic.
func (s *Server) startRuntime(ctx context.Context, cfg *config.Config) error {
	syncer, err := skillsync.New(cfg)
	if err != nil {
		return fmt.Errorf("initialize skill sync: %w", err)
	}
	s.skillSync = syncer
	s.skillDir = cfg.SkillDir
	s.configPath = cfg.FilePath
	s.sideRequestOutputTokens = cfg.SideRequestOutputTokens
	s.engine = s.buildEngine()
	// Keep application cancellation independent of request lifetimes, while
	// allowing Lifetime.Shutdown to stop a Server constructed with a live parent.
	ctx, releaseContext, ok := s.life.users.Begin(ctx)
	if !ok {
		return fmt.Errorf("server resource owner is stopping")
	}
	// Keep startup registered until New returns, even if the parent is
	// canceled during construction. Shutdown must wait for the last binding.
	defer context.AfterFunc(ctx, releaseContext)
	s.ctx = ctx
	if s.pg != nil {
		s.ctx = sideruntime.WithPublisher(s.ctx, func(snapshot dto.SideQuestionSnapshot) {
			s.side.PublishSnapshot(snapshot)
		})
	}
	s.side = sideruntime.New(s.ctx, &s.life.users)
	runtimeConfig, err := s.bindRuntime()
	if err != nil {
		return fmt.Errorf("initialize runtime bindings: %w", err)
	}
	s.sideMaintenance, err = siderequest.NewMaintenance(runtimeConfig)
	if err != nil {
		return fmt.Errorf("initialize side request maintenance: %w", err)
	}
	if err := s.sideMaintenance.Recover(s.ctx); err != nil {
		slog.Warn("recover side requests", "error", err)
	}
	if s.pg != nil {
		s.life.cron.StartSideSnapshots(s.ctx, s.sideMaintenance.Flush)
	}
	// 熔断阈值/冷却是失败路径上的热参数，启动时把全局重试策略推给 Registry 一次；
	// 之后由 component/llm 在每次保存策略成功后更新。
	models := s.agents
	models.ApplyRetryPolicy()
	// Every task uses a stable task router. An empty explicit chain is resolved by
	// that router through Agent bindings and then the global provider, so adding a
	// first chain to a running task takes effect on its very next LLM call.
	s.engine.SetAuthoritativeAgentResolver(func(t taskruntime.Handle) (*agent.Planner, *agent.Worker) {
		if t == nil || !models.TaskAvailable(t.TaskLLMState(), "planner", "worker") {
			return nil, nil
		}
		b := models.AgentsForTask(t.TaskID())
		return b.Planner, b.Worker
	})
	// Global readiness (Ready()/llm_configured): a global active LLM provider is
	// installed. Task-level runnability is separate (ReadyForTask → the resolver above).
	s.engine.SetReadiness(models.Ready)
	if s.pg != nil {
		s.life.cron.StartSkillSync(s.ctx, s.skillSync)
		startup.SeedBuiltinTools(db.NewToolSeedStoreWithDB(s.pg))
		startup.SeedPrompts(db.NewAgentStore()) // 内置 agent 默认提示词正文播种进 agent_prompts(仅空时)
		startup.SeedHostTools()                 // P2 跨任务编排工具 seed 进 tools 表(可按 agent 绑定)
		if err := startup.SeedFindingRetester(); err != nil {
			log.Printf("[retester] seed: %v", err)
		}
		s.life.cron.StartEvidenceGC(s.ctx, s.evidence)
		toolcomponent.NewInterpreter().Seed() // 自定义脚本工具:开机检测 python 解释器入库(仅空时)
		if triggers, err := triggercomponent.New(runtimeConfig); err != nil {
			log.Printf("[trigger] initialize: %v", err)
		} else {
			s.life.cron.StartScheduler(s.ctx, triggers.Init, func() {
				s.reconcileConcurrency()
				triggers.Tick()
			}) // P3 触发器调度(定时/finding/目标事件),仅自定义 agent
		}
		// 漏洞 IM 推送投递引擎。与 Scheduler 并列但独立：推送的实时性要求(3s)
		// 与触发器的业务节奏不同，且两者失败互不牵连——推送卡住不该影响 agent 触发。
		s.life.cron.StartNotifier(s.ctx, runtimeConfig)
		s.life.cron.StartMCPDiscovery(s.ctx, runtimeConfig)
		s.life.cron.StartLogPersistence(s.ctx, db.NewLogStore()) // restore history and enable async persistence
	}
	// precedence: persisted DB config > env.
	if cfg, name, ok := models.ActiveConfig(); ok {
		if err := models.Apply(cfg, name); err != nil {
			log.Printf("[engine] saved LLM config init failed — engine idle: %v", err)
		} else {
			log.Printf("[engine] LLM configured from DB: %s / %s", cfg.Provider(), cfg.Model)
		}
	} else if cfg, ok := llmruntime.FromEnv(); ok {
		if err := models.Apply(cfg, ""); err != nil {
			log.Printf("[engine] env provider init failed — engine idle: %v", err)
		} else {
			log.Printf("[engine] LLM configured from env: %s / %s", cfg.Provider(), cfg.Model)
		}
	} else {
		log.Printf("[engine] no LLM provider configured — engine idle until set via /api/llm or env")
	}
	s.restoreTaskRuntimes()
	s.life.cron.StartInitialReconcile(s.ctx, s.reconcileConcurrency)
	if s.pg != nil {
		s.startTaskArchiveWorker(runtimeConfig)
	}
	s.wireInterceptModels() // 向裁判客户端开放已有的共享 Provider
	return nil
}

// Restored deadline and worker loops must inherit the same context as new tasks,
// including the side-question checkpoint publisher installed during startup.
func (s *TaskCoordinator) restoreTaskRuntimes() {
	nodes := db.NewExplorationNodeStoreWithDB(s.pg)
	// reload tasks persisted on disk so the task list survives a restart, and
	// restore persisted paused state (so a task paused before restart stays paused).
	for _, t := range s.taskStorage().loadExisting(s.taskRegistry()) {
		lifecycle := t.LifecycleState()
		// clear stale 'running' intents from a prior crash/restart (no live worker
		// owns them) so they re-claim instead of spinning forever in the UI.
		if n, _ := nodes.ResetRunningIntents(t.Info().ExplorationID); n > 0 {
			log.Printf("[engine] task %s 重置 %d 个残留 running 意图为 open", t.TaskID(), n)
		}
		if lifecycle.Paused {
			s.engine.Pause(t.TaskID(), agent.AbortPausedOnReload)
		}
		// 任务级超时:为每个未终态、带 timeout 的任务起 deadline 协调器,独立于 planner/worker
		// loop——非活跃任务重启后也能在到点后被收尾(deadline 已过则立即走收尾时序)。
		if !lifecycle.Terminal {
			s.engine.startDeadlineCoordinator(s.ctx, t)
		}
	}
	// Restore every task that had already been admitted before shutdown. Starting
	// only the active UI task left other non-queued tasks counted as concurrency
	// occupants without live loops, which could permanently block the persistent
	// FIFO. Paused loops remain idle; queued tasks are admitted below as slots allow.
	for _, t := range s.taskRegistry().Ordered() {
		lifecycle := t.LifecycleState()
		if !lifecycle.Queued && !lifecycle.Terminal {
			s.engine.Run(s.ctx, t)
		}
	}
}
