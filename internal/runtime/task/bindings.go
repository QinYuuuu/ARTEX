package task

import (
	"context"
	"errors"
	"sync"

	"github.com/Autumn-27/artex/agent"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/lifecycle"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	"github.com/Autumn-27/artex/internal/runtime/intercept"
)

// execution binds task creation and recovery to the application scheduler.
type execution struct {
	initializer initializer
	categories  db.TaskCategoryStore
	companies   db.CompanyStore
	Interceptor intercept.Policy
	Scheduler   *scheduler
}

var errExecutionUnavailable = apperrors.New(apperrors.Unavailable, "task execution is not initialized")

// ExecutionConfig supplies application resources once at startup. All mutable
// scheduling, loop and cancellation state is allocated inside the task package.
type ExecutionConfig struct {
	Context          context.Context
	Users            lifecycle.Group
	Tasks            db.TaskStore
	Settings         db.SettingsStore
	Nodes            db.ExplorationNodeStore
	Edges            db.ExplorationEdgeStore
	Interceptor      intercept.Policy
	Events           *explorationruntime.Publisher
	RequestReconcile func(func())
	Models           Models
	Options          agent.AgentOptions
	Proxy            interface{ Snapshot() (string, string) }
	Recorder         agent.FindingRecorder
	Profiles         db.LLMStore
	Dir              string
}

// PreparedExecution exposes the engine to host tool construction before any
// application lookup can reach it. Bind installs the tools and publishes once.
type PreparedExecution struct {
	owner *taskRegistry
	exec  execution
	bound bool // protected by the engine agent cache lock
}

func (p *PreparedExecution) Engine() Engine { return p.exec.Scheduler.engine }

func PrepareExecution(registry Registry, in ExecutionConfig) (*PreparedExecution, error) {
	owner, _ := registry.(*taskRegistry)
	if owner == nil || in.Tasks == nil || in.Settings == nil || in.Nodes == nil || in.Edges == nil ||
		in.Users == nil || in.Events == nil || in.RequestReconcile == nil || in.Models == nil || in.Options == nil || in.Proxy == nil {
		return nil, errors.New("task execution resources are incomplete")
	}
	runs := newRuns()
	runs.Index, runs.Users = owner.state(), in.Users

	// One execution binding shares its operation barriers, timers and live work.
	resources := &loopResources{
		Runs: runs, Deadlines: &deadlines{Runs: runs, Store: in.Tasks},
		Events: in.Events, Nodes: in.Nodes,
	}
	control := &workControl{}
	e := &engine{
		appCtx:    in.Context,
		resources: resources, control: control,
		planner:  &planner{resources: resources, Store: in.Tasks},
		workers:  &workers{resources: resources, control: control, profiles: in.Profiles},
		settings: in.Settings, globalReady: in.Models.Ready,
	}
	e.agents = &agentCache{
		models: in.Models, store: in.Tasks, profiles: in.Profiles, resources: resources, control: control,
		dir: in.Dir, proxy: in.Proxy, options: in.Options, recorder: in.Recorder,
	}
	e.evictAgents = e.agents.evict
	resources.Resolve = e.agents.resolve
	s := &scheduler{
		decompose: e.agents.decomposeGoals,
		Runs:      runs, engine: e,
		Store: in.Tasks, Settings: in.Settings, Nodes: in.Nodes, Edges: in.Edges, Events: in.Events,
		Deadlines: resources.Deadlines, requestReconcile: in.RequestReconcile,
	}
	e.chat = newTaskChat(s)
	return &PreparedExecution{owner: owner, exec: execution{
		Interceptor: in.Interceptor, Scheduler: s,
		categories: db.NewTaskCategoryStore(), companies: db.NewCompanyStore(),
		initializer: initializer{
			providers: in.Models, nodes: in.Nodes, edges: in.Edges,
			assets: db.NewAssetStore(), anchors: db.NewExplorationAnchorStore(),
		},
	}}, nil
}

func (p *PreparedExecution) Bind(cfg *config.Config, tools agent.ToolAssembler) (Scheduler, func(), error) {
	s := p.exec.Scheduler
	cache := s.engine.agents
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if p.bound {
		return nil, nil, errors.New("task execution already bound")
	}
	cache.assembler = tools
	cache.tasks = nil
	release, err := bindExecution(cfg, p.owner, p.exec)
	if err != nil {
		cache.assembler = nil
		return nil, nil, err
	}
	p.bound = true
	return s, func() {
		release()
		cache.mu.Lock()
		cache.tasks = nil
		cache.mu.Unlock()
	}, nil
}

type binding struct {
	registry *taskRegistry
	archives archiveSignal
}

// A distinct binding token prevents an old release from removing a later
// binding, even when that binding publishes the same registry again.
var bindings sync.Map

// Bind publishes a registry from Get, NewRegistry or Lookup for queries.
// Pass the engine returned by Scheduler.Engine, or nil for a registry-only view.
func Bind(cfg *config.Config, registry Registry, source Engine) (func(), error) {
	owner, _ := registry.(*taskRegistry)
	e, ok := source.(*engine)
	if source != nil && (!ok || e == nil) {
		return nil, errors.New("expected an engine from the task runtime")
	}
	return bind(cfg, owner, e, nil)
}

// bindExecution uses the same registry sources as Bind and publishes the
// lifecycle and its read side as one binding.
func bindExecution(cfg *config.Config, registry *taskRegistry, exec execution) (func(), error) {
	if exec.Scheduler == nil || exec.Scheduler.Store == nil || exec.Scheduler.engine == nil {
		return nil, errors.New("task execution resources are incomplete")
	}
	e := exec.Scheduler.engine
	if e.appCtx == nil || e.resources == nil || e.resources.Nodes == nil || e.resources.Runs == nil ||
		e.evictAgents == nil || e.chat == nil {
		return nil, errors.New("task execution resources are incomplete")
	}
	if registry == nil || exec.Scheduler.Runs != e.resources.Runs || e.resources.Runs.Index != registry.state() {
		return nil, errors.New("task execution must share the registry index and application run state")
	}
	return bind(cfg, registry, e, &exec)
}

func bind(cfg *config.Config, owner *taskRegistry, engine *engine, exec *execution) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("task runtime ID is required")
	}
	// Binding shares the owner's membership and locks with the execution view.
	if owner == nil {
		return nil, errors.New("task runtime registry is required")
	}
	id, value := cfg.RuntimeID, &binding{
		registry: owner.forBinding(engine, exec),
		archives: archiveSignal{wake: make(chan struct{}, 1)},
	}
	if _, loaded := bindings.LoadOrStore(id, value); loaded {
		return nil, errors.New("task runtime is already registered")
	}
	return func() { bindings.CompareAndDelete(id, value) }, nil
}

// Never attach application resources to the process registry or inherit
// them when publishing an existing bound view under another identity.
func (r *taskRegistry) forBinding(engine *engine, exec *execution) *taskRegistry {
	if engine == nil && exec == nil && r.readEngine == nil && r.execution == nil {
		return r
	}
	return &taskRegistry{data: r.state(), readEngine: engine, execution: exec}
}

// Lookup resolves an initialized application registry. Unlike Get, it never
// falls back to the process registry when an application binding is missing.
func Lookup(cfg *config.Config) (Registry, error) {
	b, err := lookupBinding(cfg)
	if err != nil {
		return nil, err
	}
	return b.registry, nil
}

func lookupBinding(cfg *config.Config) (*binding, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("task runtime ID is required")
	}
	value, ok := bindings.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("task runtime is not initialized")
	}
	return value.(*binding), nil
}

// LookupExecution returns the registry and scheduler from the same application binding.
func LookupExecution(cfg *config.Config) (Registry, Scheduler, error) {
	b, err := lookupBinding(cfg)
	if err != nil {
		return nil, nil, err
	}
	if b.registry.execution == nil {
		return nil, nil, errExecutionUnavailable
	}
	return b.registry, b.registry.execution.Scheduler, nil
}

// RestoreOnStartup uses the bound application context, including its side
// question publisher. Initial FIFO reconciliation runs after this returns.
func RestoreOnStartup(cfg *config.Config) error {
	b, err := lookupBinding(cfg)
	if err != nil {
		return err
	}
	if b.registry.execution == nil {
		return errExecutionUnavailable
	}
	b.registry.execution.Scheduler.engine.restoreOnStartup(b.registry)
	return nil
}
