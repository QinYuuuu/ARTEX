package server

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/conversation"
	"github.com/Autumn-27/artex/component/siderequest"
	"github.com/Autumn-27/artex/component/skillsync"
	toolcomponent "github.com/Autumn-27/artex/component/tool"
	triggercomponent "github.com/Autumn-27/artex/component/trigger"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/enrich"
	"github.com/Autumn-27/artex/internal/chatruntime"
	"github.com/Autumn-27/artex/internal/interceptruntime"
	convruntime "github.com/Autumn-27/artex/internal/runtime/conversation"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/Autumn-27/artex/server/startup"
	"github.com/Autumn-27/artex/sidequestion"
	"github.com/Autumn-27/artex/traffic"
)

// Server owns the application runtime and its shared resource bindings.
// Dependencies are explicit: the database, stores, registry, model runtime and
// application lifetime each have a single owner outside the request path.
type Server struct {
	runtimeOnce   sync.Once
	runtimeConfig *config.Config
	runtimeErr    error

	life   *Lifetime
	engine *Engine
	agents llmruntime.TaskExecution
	ctx    context.Context

	// Data plane. The application entry point owns the database pool; the
	// stores and registry borrow it and live for the application's lifetime.
	pg        *db.DB
	assets    db.AssetStore
	taskStore db.TaskStore
	dir       string

	registry     *taskruntime.Registry
	registryOnce sync.Once

	models         *llmruntime.Runtime
	modelsOnce     sync.Once
	resourceConfig *config.Config

	settingsState   settingsruntime.State
	interceptor     component.InterceptPolicy
	interceptState  *interceptruntime.State
	interceptModels *llmruntime.ReviewModels
	traffic         *traffic.Traffic
	enrich          *enrich.Engine

	configPath              string
	sideRequestOutputTokens int
	skillDir                string // root directory for skill subdirectories
	skillSync               component.SkillSync

	// concMu serializes concurrency-cap decisions (admission + reconcile) so a
	// scheduler tick and an HTTP settings change / task creation can't both count
	// free slots off the same snapshot and over-promote past the limit.
	concMu sync.Mutex

	// Task turns own their state separately from standalone conversations.
	chatTurns         chatruntime.State
	conversationTurns convruntime.State

	side            *sideruntime.State
	sideMaintenance component.SideRequestMaintenance
	evidence        component.FindingEvidence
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
	s := &Server{
		life:      life,
		pg:        pg,
		assets:    pg.Assets(),
		taskStore: db.NewTaskStoreWithDB(pg),
		models:    llmruntime.Get(),
		registry:  taskruntime.Get(),
	}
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
		s.ctx = sidequestion.WithPublisher(s.ctx, func(snapshot dto.SideQuestionSnapshot) {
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
	s.engine.SetAuthoritativeAgentResolver(func(t *Task) (*agent.Planner, *agent.Worker) {
		if t == nil || !models.TaskAvailable(t.TaskLLMState(), "planner", "worker") {
			return nil, nil
		}
		b := models.AgentsForTask(t.ID)
		return b.Planner, b.Worker
	})
	// Global readiness (Ready()/llm_configured): a global active LLM provider is
	// installed. Task-level runnability is separate (ReadyFor → the resolver above).
	s.engine.SetReadiness(models.Ready)
	if s.pg != nil {
		wireAgentAugment(s.pg, s.skillDir, s.hostTools, s.skillRoot) // capture a skill snapshot for each run
		s.life.cron.StartSkillSync(s.ctx, s.skillSync)
		domainReg := buildDomainReg(s.assets)
		wireTools(s.pg, domainReg)              // 内置工具表：按 agent 过滤 + 覆盖描述/schema + 注入默认值
		startup.SeedPrompts(db.NewAgentStore()) // 内置 agent 默认提示词正文播种进 agent_prompts(仅空时)
		s.seedOrchestrationTools()              // P2 跨任务编排工具 seed 进 tools 表(可按 agent 绑定)
		if err := s.seedFindingRetester(); err != nil {
			log.Printf("[retester] seed: %v", err)
		}
		s.life.cron.StartEvidenceGC(s.ctx, s.evidence)
		toolcomponent.NewInterpreter().Seed() // 自定义脚本工具:开机检测 python 解释器入库(仅空时)
		conversations, convErr := conversation.New(runtimeConfig)
		if convErr != nil {
			log.Printf("[trigger] conversation service: %v", convErr)
		} else if triggers, err := triggercomponent.New(runtimeConfig, conversations, models.ChatReady); err != nil {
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
func (s *Server) restoreTaskRuntimes() {
	// reload tasks persisted on disk so the task list survives a restart, and
	// restore persisted paused state (so a task paused before restart stays paused).
	for _, t := range s.taskStorage().loadExisting(s.taskRegistry()) {
		lifecycle := t.lifecycleSnapshot()
		// clear stale 'running' intents from a prior crash/restart (no live worker
		// owns them) so they re-claim instead of spinning forever in the UI.
		if n, _ := t.Store.ResetRunningIntents(); n > 0 {
			log.Printf("[engine] task %s 重置 %d 个残留 running 意图为 open", t.ID, n)
		}
		if lifecycle.Paused {
			s.engine.Pause(t.ID, agent.AbortPausedOnReload)
		}
		// 任务级超时:为每个未终态、带 timeout 的任务起 deadline 协调器,独立于 planner/worker
		// loop——非活跃任务重启后也能在到点后被收尾(deadline 已过则立即走收尾时序)。
		if !db.IsTerminal(lifecycle.Status) {
			s.engine.startDeadlineCoordinator(s.ctx, t)
		}
	}
	// Restore every task that had already been admitted before shutdown. Starting
	// only the active UI task left other non-queued tasks counted as concurrency
	// occupants without live loops, which could permanently block the persistent
	// FIFO. Paused loops remain idle; queued tasks are admitted below as slots allow.
	for _, t := range taskHandles(s.taskRegistry().Ordered()) {
		lifecycle := t.lifecycleSnapshot()
		if !lifecycle.Queued && !db.IsTerminal(lifecycle.Status) {
			s.engine.Run(s.ctx, t)
		}
	}
}

var (
	reURL    = regexp.MustCompile(`https?://[^\s'"]+`)
	reIPPort = regexp.MustCompile(`\b((?:\d{1,3}\.){3}\d{1,3})(?::(\d{1,5}))?`)
	reDomain = regexp.MustCompile(`\b((?:[a-zA-Z0-9-]+\.)+[a-zA-Z]{2,})(?::(\d{1,5}))?`)
)

// parseTarget extracts a target (scheme, host, port) from free text, supporting
// full URLs, IP[:port] and domain[:port]. ok=false when nothing parseable.
func parseTarget(text string) (scheme, host string, port int, ok bool) {
	text = strings.TrimSpace(text)
	if m := reURL.FindString(text); m != "" {
		if u, err := url.Parse(m); err == nil && u.Hostname() != "" {
			scheme = strings.ToLower(u.Scheme)
			host = strings.ToLower(u.Hostname())
			port = portOr(u.Port(), defaultPort(scheme))
			return scheme, host, port, true
		}
	}
	if m := reIPPort.FindStringSubmatch(text); m != nil {
		host = m[1]
		port = portOr(m[2], 80)
		return schemeForPort(port), host, port, true
	}
	if m := reDomain.FindStringSubmatch(text); m != nil {
		host = strings.ToLower(m[1])
		if m[2] == "" {
			return "https", host, 443, true
		}
		port = portOr(m[2], 443)
		return schemeForPort(port), host, port, true
	}
	return "", "", 0, false
}

func portOr(s string, d int) int {
	if n, err := strconv.Atoi(s); err == nil && n > 0 {
		return n
	}
	return d
}
func defaultPort(scheme string) int {
	if scheme == "http" {
		return 80
	}
	return 443
}
func schemeForPort(p int) string {
	if p == 443 || p == 8443 {
		return "https"
	}
	return "http"
}

// llmHost returns the host of the configured LLM endpoint (to keep it out of scope).
func (s *Server) llmHost() string {
	cfg, _, _ := s.modelRuntime().Current()
	base := cfg.BaseURL
	if base == "" {
		return ""
	}
	if u, err := url.Parse(base); err == nil {
		return strings.ToLower(u.Hostname())
	}
	return ""
}

func (s *Server) seed(t *Task, text string) {
	scheme, host, port, ok := parseTarget(text)
	if !ok {
		log.Printf("[seed] task %s: 未能从 %q 解析出目标 host/IP，不创建站点（请手动配置 scope）", t.ID, text)
		return
	}
	// P0-1 guard: never treat the configured LLM gateway as a target.
	if gw := s.llmHost(); gw != "" && host == gw {
		log.Printf("[seed] task %s: 目标 %q 是 LLM 网关，拒绝作为渗透目标", t.ID, host)
		return
	}

	u := scheme + "://" + host
	if !(scheme == "https" && port == 443) && !(scheme == "http" && port == 80) {
		u += ":" + strconv.Itoa(port)
	}
	var rootID int64
	if as := s.assets; as != nil {
		taskID, _ := strconv.ParseInt(t.ID, 10, 64)
		if net.ParseIP(host) != nil {
			rootID, _ = as.UpsertIP(db.UpsertIPReq{IP: host, TaskID: taskID})
		} else if scheme == "https" || scheme == "http" {
			rootID, _ = as.UpsertHTTPService(db.UpsertHTTPServiceReq{URL: u, TaskID: taskID})
		} else {
			rootID, _ = as.UpsertRootDomain(db.UpsertRootDomainReq{Domain: host, TaskID: taskID})
		}
		if rootID > 0 {
			_ = as.SetTaskAssetSource(taskID, rootID, "task", "由任务描述或目标初始化", nil)
		}
	}
	// anchor the seeded assets to this task's begin root as lineage/provenance
	// (the asset graph is global and shared; anchoring no longer gates reads).
	if rootID > 0 {
		if begin, _ := t.Store.OriginFactID(); begin > 0 {
			_ = t.Store.Anchor(begin, rootID)
		}
	}
	log.Printf("[seed] task %s: 目标站点 %s", t.ID, u)
	// 不在这里 Notify:首轮是否触发统一由 engine.Run 的 HasActiveIntent 决定(种子意图任务
	// 跳过首轮)。seed 早于 Run 执行,若在此 Notify 会 buffered 到通道、被 plannerLoop 启动时
	// 消费掉而绕过 Run 的门控 → 种子任务仍误触发首轮。
}

// seedFirstIntent writes ONE open intent (summary = 描述+目标) into the task's
// frontier at creation, so a worker can claim and run it immediately without first
// waiting a planner round. Mirrors a planner top-level intent: it links from the
// origin fact (RelDerivedFrom) so it still traces back to a fact node. Best-effort —
// a failure just falls back to the normal planner-driven flow.
func (s *Server) seedFirstIntent(t *Task) {
	summary := fmt.Sprintf("完成任务目标：%s（任务：%s）", t.Goal, t.Description)
	id, err := t.Store.AddIntent(map[string]any{"summary": summary}, 8, nil, "seed")
	if err != nil {
		log.Printf("[seed] task %s: 下发种子意图失败: %v", t.ID, err)
		return
	}
	if origin, _ := t.Store.OriginFactID(); origin > 0 {
		_ = t.Store.Link(origin, db.RelDerivedFrom, id)
	}
	log.Printf("[seed] task %s: 已下发种子意图 #%d", t.ID, id)
}

func findingProvenanceInTask(contextTask *Task, findingTaskID *int64) (sourceTaskID string, inherited, allowed bool) {
	if contextTask == nil || findingTaskID == nil {
		return "", false, false
	}
	contextID, err := strconv.ParseInt(contextTask.ID, 10, 64)
	if err != nil {
		return "", false, false
	}
	if *findingTaskID == contextID {
		return "", false, true
	}
	for _, sourceID := range contextTask.lifecycleSnapshot().SourceTaskIDs {
		if sourceID == *findingTaskID {
			return i64s(sourceID), true, true
		}
	}
	return "", false, false
}

// fallbackChat is the no-LLM human-steering handler: simple命令 + 态势摘要.
func (s *Server) fallbackChat(t *Task, msg string) string {
	m := strings.TrimSpace(msg)
	lower := strings.ToLower(m)
	switch {
	case strings.HasPrefix(m, "意图") || strings.HasPrefix(lower, "intent"):
		text := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(m, "意图"), "intent"))
		_, _ = t.Store.AddIntent(map[string]any{"summary": text}, 9, nil, "human")
		return "已注入一条高优先级意图：" + text
	case strings.HasPrefix(m, "提示") || strings.HasPrefix(lower, "hint"):
		text := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(m, "提示"), "hint"))
		_, _ = t.Store.AddNode(db.KindHint, map[string]any{"text": text}, 0, "active", "human", nil)
		return "已记录提示，规划者下次会读到：" + text
	default:
		assetCounts, _ := s.assets.CountsByType()
		assets := 0
		for _, c := range assetCounts {
			assets += c
		}
		fnd, _ := t.Store.ListByKind(db.KindFinding, 1000)
		fr, _ := t.Store.Frontier(1000)
		return fmt.Sprintf("（规则模式，未配置 LLM）当前态势：资产 %d，待领意图 %d，确认发现 %d。\n可用指令：以\"意图 ...\"注入意图，\"提示 ...\"给规划者提示。", assets, len(fr), len(fnd))
	}
}
