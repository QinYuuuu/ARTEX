package task

import (
	"context"
	"errors"
	"log"
	"time"

	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/internal/runtime/internal/taskstate"
)

// RunTask uses the application lifetime even when selection was requested via HTTP.
func (e *engine) RunTask(id string) {
	if task, ok := e.resources.Runs.Index.LookupExact(id); ok {
		e.run(task)
	}
}

func (e *engine) restoreOnStartup(r *taskRegistry) {
	// A previous process may have stopped with claimed intents. Only newly
	// loaded tasks need recovery. Existing handles may still have live owners.
	for _, t := range r.loadExisting() {
		state := t.LifecycleState()
		if n, _ := e.resources.Intents.ResetRunningIntents(t.Info().ExplorationID); n > 0 {
			log.Printf("[engine] task %s 重置 %d 个残留 running 意图为 open", t.TaskID(), n)
		}
		e.restoreState(t, state)
	}
	// Start every admitted task, including idle paused loops, after restoring
	// all barriers. The active UI selection does not determine execution.
	for _, t := range r.state().Ordered() {
		state := t.LifecycleState()
		if !state.Queued && !state.Terminal {
			e.run(t)
		}
	}
}

// Absolute deadlines remain active during pauses and while waiting in FIFO.
func (e *engine) restoreState(t taskstate.Handle, state LifecycleState) {
	if state.Paused {
		e.Pause(t.TaskID(), PauseOnReload)
	}
	if !state.Terminal {
		e.startDeadline(t)
	}
}

// DrainTask uses the caller's shared deletion or archive deadline.
func (e *engine) DrainTask(ctx context.Context, id, busyMessage string) error {
	e.chat.Cancel(id, apperrors.AbortTaskDeleted)
	if err := e.waitIdle(ctx, id); err != nil {
		return errors.New(busyMessage)
	}
	return nil
}

func (e *engine) waitIdle(ctx context.Context, id string) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		busy := e.chat.Busy(id)
		if e.resources.Runs.InflightCount(id) == 0 && !busy {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
