package task

import (
	"context"
	"sync"
	"sync/atomic"

	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/internal/lifecycle"
)

// runState owns execution state shared by task loops, deadlines and request handlers.
// The scheduler serializes admission separately from these per-operation barriers.
type runState struct {
	Registry *taskRegistry
	Users    *lifecycle.Group

	inflight sync.Map // task ID -> *atomic.Int64
	started  sync.Map // taskID -> bool, so Run is idempotent per task
	llmCalls sync.Map // taskID -> *atomic.Int64, actual planner/worker/main-agent LLM calls
	paused   sync.Map // taskID -> bool, user-paused (planner + workers idle but loops alive)
	deleting sync.Map // taskID -> bool, delete barrier (no new task-owned writes)

	// deleteMu makes installing the delete barrier atomic with registering a new
	// task operation. Once BeginDelete returns, every admitted writer is reflected
	// in inflight and every later writer is rejected.
	deleteMu sync.RWMutex

	// Every long-lived task goroutine (planner, workers and deadline coordinator)
	// runs under one task-scoped context. Successful deletion cancels that context,
	// waits for all goroutines, then releases every task-level reference.
	runtimeMu sync.Mutex
	runtimes  map[string]*taskRuntime

	// A pause cancels the current execution without stopping the task loops.
	execMu     sync.Mutex
	executions map[string]executionContext
}

type executionContext struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
}

func newRuns() *runState {
	return &runState{
		executions: make(map[string]executionContext),
		runtimes:   map[string]*taskRuntime{},
	}
}

type taskRuntime struct {
	ctx    context.Context
	cancel context.CancelFunc
	closed chan struct{}

	mu       sync.Mutex
	stopping bool
	wg       sync.WaitGroup
}

func newTaskRuntime(parent context.Context, users *lifecycle.Group, count int) *taskRuntime {
	finish := func() {}
	if users != nil {
		var ok bool
		parent, finish, ok = users.Begin(parent)
		if !ok {
			return nil
		}
	}
	ctx, cancel := context.WithCancel(parent)
	rt := &taskRuntime{ctx: ctx, cancel: cancel, closed: make(chan struct{})}
	// The first batch is already admitted, even if parent is canceled.
	rt.wg.Add(count)
	context.AfterFunc(ctx, func() { rt.shutdown(finish) })
	return rt
}

func (rt *taskRuntime) reserve(count int) bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	// Cancellation can be visible before the shutdown callback runs.
	if rt.stopping || rt.ctx.Err() != nil {
		return false
	}
	rt.wg.Add(count)
	return true
}

func (rt *taskRuntime) launch(loops ...func(context.Context)) {
	for _, loop := range loops {
		go func() {
			defer rt.wg.Done()
			loop(rt.ctx)
		}()
	}
}

func (rt *taskRuntime) shutdown(finish func()) {
	rt.mu.Lock()
	rt.stopping = true
	rt.mu.Unlock()

	rt.wg.Wait()
	finish()
	close(rt.closed)
}

func (rt *taskRuntime) stopAndWait() {
	rt.cancel()
	<-rt.closed
}

// Pause stops a task: marks it paused AND cancels any in-flight planner/worker run
// for it (a long worker.Execute would otherwise keep going until it finishes).
func (e *runState) Pause(taskID string, cause error) {
	e.paused.Store(taskID, true)
	e.CancelExec(taskID, cause)
}

// BeginDelete installs an execution barrier before task data/files are removed.
// The temporary pause is not a user pause. The scheduler serializes this transition
// with lifecycle admission and tells AbortDelete whether the persisted task is
// paused/queued if cleanup fails.
func (e *runState) BeginDelete(taskID string) bool {
	e.deleteMu.Lock()
	if _, loaded := e.deleting.LoadOrStore(taskID, true); loaded {
		e.deleteMu.Unlock()
		return false
	}
	e.paused.Store(taskID, true)
	e.deleteMu.Unlock()
	e.CancelExec(taskID, apperrors.AbortTaskDeleted)
	return true
}

func (e *runState) AbortDelete(taskID string, keepPaused bool) {
	e.deleteMu.Lock()
	if !e.IsDeleting(taskID) {
		e.deleteMu.Unlock()
		return
	}
	e.deleting.Delete(taskID)
	if !keepPaused {
		e.paused.Delete(taskID)
	}
	e.deleteMu.Unlock()
	if !keepPaused && e.Registry != nil {
		if t, ok := e.Registry.LookupExact(taskID); ok {
			t.Notify()
		}
	}
}

func (e *runState) IsDeleting(taskID string) bool {
	_, ok := e.deleting.Load(taskID)
	return ok
}

// The caller holds deleteMu for reading, keeping the runtime registered
// while we reserve additional loops outside the registry lock.
func (e *runState) registerTaskRoutines(parent context.Context, taskID string, count int) *taskRuntime {
	e.runtimeMu.Lock()
	rt := e.runtimes[taskID]
	if rt != nil {
		e.runtimeMu.Unlock()
		if !rt.reserve(count) {
			return nil
		}
		return rt
	}

	defer e.runtimeMu.Unlock()
	rt = newTaskRuntime(parent, e.Users, count)
	if rt != nil {
		e.runtimes[taskID] = rt
	}
	return rt
}

// reserve registers every loop before releasing the delete barrier.
func (e *runState) reserve(ctx context.Context, id string, started *sync.Map, count int) (rt *taskRuntime, duplicate bool) {
	e.deleteMu.RLock()
	defer e.deleteMu.RUnlock()
	if e.IsDeleting(id) {
		return nil, false
	}
	if _, loaded := started.LoadOrStore(id, true); loaded {
		return nil, true
	}
	rt = e.registerTaskRoutines(ctx, id, count)
	if rt == nil {
		started.Delete(id)
	}
	return rt, false
}

// StartLoops starts the planner and workers together, or signals an existing planner.
func (e *runState) StartLoops(ctx context.Context, t Handle, onStart func(), loops ...func(context.Context)) bool {
	rt, duplicate := e.reserve(ctx, t.TaskID(), &e.started, len(loops))
	if duplicate {
		t.Notify()
	}
	if rt == nil {
		return false
	}
	if onStart != nil {
		onStart()
	}
	rt.launch(loops...)
	return true
}

// StopTask permanently stops every long-lived goroutine and removes all execution
// state for a successfully deleted task. The delete barrier remains installed
// until cleanup finishes, so no new task operation can race the teardown.
func (e *runState) StopTask(taskID string, cleanup func()) {
	e.deleteMu.Lock()
	e.deleting.Store(taskID, true)
	e.deleteMu.Unlock()

	e.CancelExec(taskID, apperrors.AbortTaskDeleted)
	e.runtimeMu.Lock()
	rt := e.runtimes[taskID]
	e.runtimeMu.Unlock()
	if rt != nil {
		rt.stopAndWait()
	}

	e.execMu.Lock()
	delete(e.executions, taskID)
	e.execMu.Unlock()

	e.runtimeMu.Lock()
	if e.runtimes[taskID] == rt {
		delete(e.runtimes, taskID)
	}
	e.runtimeMu.Unlock()

	e.started.Delete(taskID)
	e.llmCalls.Delete(taskID)
	e.paused.Delete(taskID)
	e.inflight.Delete(taskID)
	if cleanup != nil {
		cleanup()
	}
	e.deleteMu.Lock()
	e.deleting.Delete(taskID)
	e.deleteMu.Unlock()
}

// CancelExec cancels a task's current per-task exec context (any in-flight
// planner.Plan / worker.Execute), if present. Shared by Pause and the settle
// sequence's hard-drain backstop.
func (e *runState) CancelExec(taskID string, cause error) {
	e.execMu.Lock()
	if cancel := e.executions[taskID].cancel; cancel != nil {
		cancel(cause)
	}
	e.execMu.Unlock()
}

// Resume un-pauses a task and nudges a fresh planning round. The next exec under
// it gets a fresh (uncancelled) context.
func (e *runState) Resume(t Handle) {
	// BeginDelete owns the pause barrier once deletion starts. A concurrent
	// resume must never clear it and let a planner/worker re-enter while cleanup
	// is waiting for task operations to drain.
	if t == nil {
		return
	}
	e.deleteMu.RLock()
	defer e.deleteMu.RUnlock()
	if e.IsDeleting(t.TaskID()) {
		return
	}
	e.paused.Delete(t.TaskID())
	t.Notify()
}

// ExecContext returns a live per-task context derived from parent, recreating
// it if a prior pause cancelled it.
func (e *runState) ExecContext(parent context.Context, taskID string) context.Context {
	e.execMu.Lock()
	defer e.execMu.Unlock()
	if e.IsPaused(taskID) || e.IsDeleting(taskID) {
		// never hand out a live context while paused (guards the claim→Execute race)
		c, cancel := context.WithCancelCause(parent)
		cancel(apperrors.AbortPausedRaceGuard)
		return c
	}
	if c := e.executions[taskID].ctx; c != nil && c.Err() == nil {
		return c
	}
	c, cancel := context.WithCancelCause(parent)
	e.executions[taskID] = executionContext{ctx: c, cancel: cancel}
	return c
}

// IsPaused reports whether a task is user-paused.
func (e *runState) IsPaused(taskID string) bool {
	v, ok := e.paused.Load(taskID)
	return ok && v.(bool)
}

// Started reports whether the engine loops are running for a task.
func (e *runState) Started(taskID string) bool {
	_, ok := e.started.Load(taskID)
	return ok
}

// BeginLLMCall/EndLLMCall track actual provider calls separately from the
// scheduler's task-operation counter. A task can have live loops while all of
// them are waiting for a trigger; that state must remain idle in the UI.
func (e *runState) BeginLLMCall(taskID string) {
	v, _ := e.llmCalls.LoadOrStore(taskID, new(atomic.Int64))
	v.(*atomic.Int64).Add(1)
}

func (e *runState) EndLLMCall(taskID string) {
	if v, ok := e.llmCalls.Load(taskID); ok {
		p := v.(*atomic.Int64)
		for n := p.Load(); n > 0; n = p.Load() {
			if p.CompareAndSwap(n, n-1) {
				return
			}
		}
	}
}

func (e *runState) ActiveLLMCalls(taskID string) int64 {
	if v, ok := e.llmCalls.Load(taskID); ok {
		return v.(*atomic.Int64).Load()
	}
	return 0
}

// ---------- 在跑计数(worker.Execute + planner.Plan),用于 drain ----------

// BeginOperation pairs a successful registration with its release.
func (e *runState) BeginOperation(id string) (func(), bool) {
	if !e.BeginTaskOperation(id) {
		return nil, false
	}
	return func() { e.EndTaskOperation(id) }, true
}

// BeginTaskOperation atomically registers a task-owned operation unless deletion
// has already installed its barrier. The delete handler can therefore wait for
// inflight==0 without a check-then-start race recreating files after cleanup.
func (e *runState) BeginTaskOperation(taskID string) bool {
	e.deleteMu.RLock()
	defer e.deleteMu.RUnlock()
	if e.IsDeleting(taskID) {
		return false
	}
	v, _ := e.inflight.LoadOrStore(taskID, new(atomic.Int64))
	v.(*atomic.Int64).Add(1)
	return true
}

func (e *runState) EndTaskOperation(taskID string) {
	if v, ok := e.inflight.Load(taskID); ok {
		v.(*atomic.Int64).Add(-1)
	}
}

func (e *runState) InflightCount(taskID string) int64 {
	if v, ok := e.inflight.Load(taskID); ok {
		return v.(*atomic.Int64).Load()
	}
	return 0
}

func (e *runState) BeginTurn(ctx context.Context) (context.Context, func(), bool) {
	return e.Users.Begin(ctx)
}

func (e *runState) LookupExact(id string) (Handle, bool) {
	return e.Registry.LookupExact(id)
}
