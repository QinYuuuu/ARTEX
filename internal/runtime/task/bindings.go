package task

import (
	"errors"
	"sync"

	"github.com/Autumn-27/artex/config"
)

type binding struct {
	queries  Queries
	archives ArchiveSignal
}

// A distinct binding token prevents an old release from removing a later
// binding, even when that binding publishes the same registry again.
var bindings sync.Map

// Bind publishes a registry from Get, NewRegistry or Lookup with its engine.
// Registry-only owners can omit the engine by passing nil.
func Bind(cfg *config.Config, registry Registry, engine EngineReader) (func(), error) {
	return bind(cfg, registry, engine, nil)
}

// BindExecution uses the same registry sources as Bind and publishes the
// lifecycle and its read side as one binding.
func BindExecution(cfg *config.Config, registry Registry, engine EngineReader, exec Execution) (func(), error) {
	if exec.Context == nil || exec.Runner == nil || exec.Tasks == nil || exec.Deletion == nil ||
		exec.Admission == nil || exec.Engine == nil || exec.RequestReconcile == nil || exec.EvictAgents == nil ||
		exec.Drain.Chat == nil || exec.Drain.Runs == nil || exec.Drain.SideQuestions == nil {
		return nil, errors.New("task execution resources are incomplete")
	}
	return bind(cfg, registry, engine, &exec)
}

func bind(cfg *config.Config, registry Registry, engine EngineReader, exec *Execution) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("task runtime ID is required")
	}
	// Binding shares the owner's membership and locks with the execution view.
	owner, ok := registry.(*taskRegistry)
	if !ok || owner == nil {
		return nil, errors.New("task runtime registry is required")
	}
	id, value := cfg.RuntimeID, &binding{
		queries:  Queries{registry: owner.forBinding(engine, exec), engine: engine},
		archives: ArchiveSignal{wake: make(chan struct{}, 1)},
	}
	if _, loaded := bindings.LoadOrStore(id, value); loaded {
		return nil, errors.New("task runtime is already registered")
	}
	return func() { bindings.CompareAndDelete(id, value) }, nil
}

// Never attach application resources to the process registry or inherit
// them when publishing an existing bound view under another identity.
func (r *taskRegistry) forBinding(engine EngineReader, exec *Execution) *taskRegistry {
	if exec == nil && r.execution == nil {
		return r
	}
	return &taskRegistry{data: r.state(), execution: exec, engine: engine}
}

// Lookup resolves an initialized application registry. Unlike Get, it never
// falls back to the process registry when an application binding is missing.
func Lookup(cfg *config.Config) (Registry, error) {
	q, err := LookupQueries(cfg)
	if err != nil {
		return nil, err
	}
	return q.registry, nil
}

// LookupQueries obtains both dependencies from the same application binding.
func LookupQueries(cfg *config.Config) (*Queries, error) {
	b, err := lookupBinding(cfg)
	if err != nil {
		return nil, err
	}
	return &b.queries, nil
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

// LookupExecution resolves both component interfaces from a single binding.
func LookupExecution(cfg *config.Config) (Registry, TaskReader, error) {
	q, err := LookupQueries(cfg)
	if err != nil {
		return nil, nil, err
	}
	if q.registry.execution == nil {
		return nil, nil, errExecutionUnavailable
	}
	return q.registry, q, nil
}

// LookupGoalDecomposer borrows only the first-round model operation.
func LookupGoalDecomposer(cfg *config.Config) (GoalDecomposer, error) {
	q, err := LookupQueries(cfg)
	if err != nil {
		return nil, err
	}
	r := q.registry
	if r.execution == nil || r.execution.Goals == nil {
		return nil, errExecutionUnavailable
	}
	return r.execution.Goals, nil
}

// ArchiveSignal coalesces wakeups for one application's archive worker.
// The durable queue remains the source of truth.
type ArchiveSignal struct {
	wake chan struct{}
}

func (s *ArchiveSignal) NotifyWorker() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *ArchiveSignal) Wake() <-chan struct{} { return s.wake }

// LookupArchives pairs the live task registry with the worker for this binding.
// Applications sharing task membership still have independent workers.
func LookupArchives(cfg *config.Config) (Registry, *ArchiveSignal, error) {
	b, err := lookupBinding(cfg)
	if err != nil {
		return nil, nil, err
	}
	return b.queries.registry, &b.archives, nil
}
