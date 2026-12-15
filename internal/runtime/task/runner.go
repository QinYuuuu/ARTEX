package task

import (
	"context"
	"fmt"
)

func (r *engine) StartDeadline(ctx context.Context, t Handle) {
	r.Deadlines.Start(ctx, t, r.planner.finalRound)
}

func (r *engine) StopTask(id string) {
	r.runState.StopTask(id, func() {
		r.Events.Forget(id)
		r.planner.Forget(id)
		r.Deadlines.Reset(id)
	})
}

func (r *engine) Run(ctx context.Context, t Handle) {
	info := t.Info()
	workers := r.settings.Workers()
	loops := make([]func(context.Context), 0, 1+workers)
	loops = append(loops, func(ctx context.Context) { r.planner.Loop(ctx, t) })
	for i := range workers {
		name := fmt.Sprintf("work#%d", i+1)
		loops = append(loops, func(ctx context.Context) { r.workers.Loop(ctx, t, name) })
	}
	if !r.runState.StartLoops(ctx, t, func() { r.Events.Touch(info.ID) }, loops...) {
		return
	}
	r.StartDeadline(ctx, t)
	// Include both open and running intents. A worker may have already claimed
	// a seed between loop startup and this check.
	if has, _ := r.Intents.HasActiveIntent(info.ExplorationID); !has {
		t.Notify()
	}
}
