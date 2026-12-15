package task

import (
	"log"

	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
)

// RestoreOnStartup uses the bound application context, including its side
// question publisher. Initial FIFO reconciliation runs after this returns.
func RestoreOnStartup(cfg *config.Config) error {
	b, err := lookupBinding(cfg)
	if err != nil {
		return err
	}
	r := b.queries.registry
	if r.execution == nil {
		return errExecutionUnavailable
	}
	r.restoreOnStartup(db.NewExplorationNodeStore())
	return nil
}

func (r *taskRegistry) restoreOnStartup(nodes db.ExplorationNodeStore) {
	exec := r.execution
	// A previous process may have stopped with claimed intents. Only newly
	// loaded tasks need recovery. Existing handles may still have live owners.
	for _, t := range r.LoadExisting(exec.Tasks, exec.Interceptor) {
		state := t.LifecycleState()
		if n, _ := nodes.ResetRunningIntents(t.Info().ExplorationID); n > 0 {
			log.Printf("[engine] task %s 重置 %d 个残留 running 意图为 open", t.TaskID(), n)
		}
		exec.restoreState(t, state)
	}
	// Start every admitted task, including idle paused loops, after restoring
	// all barriers. The active UI selection does not determine execution.
	for _, t := range r.Ordered() {
		state := t.LifecycleState()
		if !state.Queued && !state.Terminal {
			exec.Engine.Run(exec.Context, t)
		}
	}
}

// Absolute deadlines remain active during pauses and while waiting in FIFO.
func (e *execution) restoreState(t Handle, state LifecycleState) {
	if state.Paused {
		e.Engine.Pause(t.TaskID(), PauseOnReload)
	}
	if !state.Terminal {
		e.Engine.StartDeadline(e.Context, t)
	}
}
