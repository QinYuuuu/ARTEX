package task

import "github.com/Autumn-27/artex/common/dto"

func (s *scheduler) startAdmittedTask(t Handle, mode string) {
	id := t.TaskID()
	if mode == "bootstrap" {
		_, finish, ok := s.Runs.Users.Begin(s.Context)
		if !ok {
			return
		}
		release, ok := s.engine.BeginOperation(id)
		if !ok {
			finish()
			return
		}
		// A first-run task may have kept the execution pause barrier while waiting
		// in the concurrency queue. Clear it only after operation admission, or
		// bootstrapTask's first ExecContext call would return a cancelled
		// context and silently strand the dequeued task.
		if s.Runs.IsPaused(id) {
			s.Runs.Resume(t)
		}
		go func() {
			defer finish()
			defer release()
			s.bootstrapTask(t)
		}()
		return
	}
	s.engine.Run(s.Context, t)
	s.Runs.Resume(t)
	// Run returns early for an already-started task. Explicitly ensure a timeout
	// coordinator exists after resume; Reset cleared the completed
	// coordinator's marker and the next real call will stamp a fresh deadline.
	s.engine.StartDeadline(s.Context, t)
}

// bootstrapTask runs within the bootstrap operation reserved by admission.
// A pause or delete during round zero must not start the planner and workers.
func (s *scheduler) bootstrapTask(t Handle) {
	if t == nil {
		return
	}
	info := t.Info()
	ctx := s.Runs.ExecContext(s.Context, info.ID)
	if ctx.Err() != nil || s.Runs.IsDeleting(info.ID) {
		return
	}
	s.Events.Emit(info, dto.ActivityEvent{Worker: "planner", Kind: "round",
		Summary: "第 0 轮目标拆解"})
	summaries := s.Goals.Initialize(ctx, info)
	if ctx.Err() != nil || s.Runs.IsDeleting(info.ID) {
		return
	}
	for _, summary := range summaries {
		s.Events.Emit(info, dto.ActivityEvent{Worker: "planner", Kind: "text", Summary: summary})
	}
	if ctx.Err() != nil || s.Runs.IsDeleting(info.ID) {
		return
	}
	s.engine.Run(s.Context, t)
}
