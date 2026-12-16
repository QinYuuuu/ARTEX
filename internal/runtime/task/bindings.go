package task

import (
	"context"
	"errors"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/lifecycle"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	"github.com/Autumn-27/artex/internal/runtime/siderequest"
)

// GoalDecomposer runs the task-bound model and streams its execution activity.
type GoalDecomposer func(context.Context, dto.TaskInfo) []dto.GoalInput

// execution binds task creation and recovery to the application scheduler.
type execution struct {
	Recovery    component.TaskRecovery
	Interceptor component.Intercept
	Scheduler   *scheduler
	Goals       GoalDecomposer
}

var errExecutionUnavailable = apperrors.New(apperrors.Unavailable, "task execution is not initialized")

// ExecutionConfig supplies application resources once at startup. All mutable
// scheduling, loop and cancellation state is allocated inside the task package.
type ExecutionConfig struct {
	Context          context.Context
	Users            *lifecycle.Group
	Tasks            db.TaskStore
	Recovery         component.TaskRecovery
	Settings         component.Settings
	Intents          component.TaskIntents
	Interceptor      component.Intercept
	Events           *explorationruntime.Publisher
	Chat             ChatTurns
	Side             *siderequest.State
	DrainSide        func(context.Context, string) error
	RequestReconcile func(func())
	Models           Models
	Agents           Agents
}

// BindExecution publishes a single scheduler and engine for this application.
// Agent resolution is deferred until the model runtime is ready.
func BindExecution(cfg *config.Config, registry Registry, in ExecutionConfig) (Scheduler, func(), error) {
	if in.Tasks == nil || in.Users == nil || in.Events == nil || in.Settings == nil || in.RequestReconcile == nil ||
		in.Agents == nil || in.Models == nil || in.Side == nil {
		return nil, nil, errors.New("task execution resources are incomplete")
	}
	owner, _ := registry.(*taskRegistry)
	runs := newRuns()
	runs.Registry, runs.Users = owner, in.Users

	// One execution binding shares its operation barriers, timers and live work.
	resources := &loopResources{
		Runs: runs, Deadlines: &deadlines{Runs: runs, Store: in.Tasks},
		Events: in.Events, Intents: in.Intents, Resolve: in.Agents.ResolveTaskAgents,
	}
	control := &workControl{}
	e := &engine{
		appCtx: in.Context, evictAgents: in.Models.EvictTask,
		chat: in.Chat, drainSide: in.DrainSide,
		resources: resources, control: control,
		planner:  &planner{resources: resources, Store: in.Tasks},
		workers:  &workers{resources: resources, control: control, RetryRules: in.Models.WorkerRetryRules},
		settings: in.Settings, side: in.Side, globalReady: in.Models.Ready,
	}
	s := &scheduler{
		registry: owner, Runs: runs, engine: e,
		Store: in.Tasks, Settings: in.Settings, Events: in.Events,
		Deadlines: resources.Deadlines, requestReconcile: in.RequestReconcile,
	}
	release, err := bindExecution(cfg, owner, execution{
		Recovery: in.Recovery, Interceptor: in.Interceptor, Scheduler: s, Goals: in.Agents.DecomposeGoals,
	})
	if err != nil {
		return nil, nil, err
	}
	return s, release, nil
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
	if exec.Recovery == nil || exec.Scheduler == nil || exec.Scheduler.engine == nil {
		return nil, errors.New("task execution resources are incomplete")
	}
	e := exec.Scheduler.engine
	if e.appCtx == nil || e.resources == nil || e.resources.Intents == nil || e.resources.Runs == nil ||
		e.evictAgents == nil || e.chat == nil || e.drainSide == nil {
		return nil, errors.New("task execution resources are incomplete")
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

// LookupGoalDecomposer borrows only the first-round model operation.
func LookupGoalDecomposer(cfg *config.Config) (GoalDecomposer, error) {
	b, err := lookupBinding(cfg)
	if err != nil {
		return nil, err
	}
	r := b.registry
	if r.execution == nil || r.execution.Goals == nil {
		return nil, errExecutionUnavailable
	}
	return r.execution.Goals, nil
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
