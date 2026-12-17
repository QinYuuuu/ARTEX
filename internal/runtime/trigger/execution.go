package trigger

import (
	"log"

	"github.com/Autumn-27/artex/common/dto"
)

// Submit queues the event or starts a run under the application lifetime.
func (s *state) Submit(event dto.TriggerFire, behavior dto.TriggerBehavior) {
	s.dispatch(s.enqueue(event, behavior))
}

// Merge outside the lock. Restore the unused events before launching a run
// so even an immediate completion sees the original order.
func (s *state) dispatch(b batch) {
	for len(b.events) > 0 {
		run, rest := coalesce(b.events, b.behavior)
		var next batch
		if len(b.events) > 1 {
			next = s.restore(run.AgentKey, rest)
		}
		go s.runOne(run, b.finish)
		b = next
	}
}

func (s *state) runOne(run dto.TriggerFire, finish func()) {
	defer finish()
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[trigger] run for %s panicked: %v", run.AgentKey, r)
		}
		// Keep the lifecycle reservation until the queue has handed off any
		// successor. No application resources may be used after finish.
		s.dispatch(s.complete(run.AgentKey))
	}()
	if err := s.turns.RunNew(run.AgentKey, run.Title, run.Message); err != nil {
		log.Printf("[trigger] create conversation for %s failed: %v", run.AgentKey, err)
	}
}
