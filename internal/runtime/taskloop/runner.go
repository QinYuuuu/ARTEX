package taskloop

import (
	"context"
	"fmt"

	"github.com/Autumn-27/artex/component"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// Runner starts and drains the planner, workers and deadline timer under the
// same deletion barrier. All three borrow the same task lifetime.
type Runner struct {
	Planner  *Planner
	Workers  *Workers
	Settings component.Settings
}

var _ taskruntime.Runner = (*Runner)(nil)

func (r *Runner) StartDeadline(ctx context.Context, t taskruntime.Handle) {
	r.Planner.Deadlines.Start(ctx, t, r.Planner.FinalRound)
}

func (r *Runner) BeginOperation(id string) (func(), bool) {
	return r.Planner.Runs.BeginOperation(id)
}

func (r *Runner) StopTask(id string) {
	r.Planner.Runs.StopTask(id, func() {
		r.Planner.Events.Forget(id)
		r.Planner.Forget(id)
		r.Planner.Deadlines.Reset(id)
	})
}

func (r *Runner) Run(ctx context.Context, t taskruntime.Handle) {
	info := t.Info()
	workers := r.Settings.Workers()
	loops := make([]func(context.Context), 0, 1+workers)
	loops = append(loops, func(ctx context.Context) { r.Planner.Loop(ctx, t) })
	for i := range workers {
		name := fmt.Sprintf("work#%d", i+1)
		loops = append(loops, func(ctx context.Context) { r.Workers.Loop(ctx, t, name) })
	}
	if !r.Planner.Runs.StartLoops(ctx, t, func() { r.Planner.Events.Touch(info.ID) }, loops...) {
		return
	}
	r.StartDeadline(ctx, t)
	// Include both open and running intents. A worker may have already claimed
	// a seed between loop startup and this check.
	if has, _ := r.Planner.Intents.HasActiveIntent(info.ExplorationID); !has {
		t.Notify()
	}
}
