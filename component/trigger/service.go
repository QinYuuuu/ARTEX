// Package trigger owns trigger condition evaluation, merge rules, message
// assembly and the business run for one fired event. The per-agent queues,
// run counts, behavior snapshots and their lock live in internal/runtime/trigger.
package trigger

import (
	"fmt"
	"log"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/conversation"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	triggerruntime "github.com/Autumn-27/artex/internal/runtime/trigger"
)

type service struct {
	store   db.TriggerStore
	agents  db.AgentStore
	run     component.Conversation
	runtime triggerruntime.Queue
	models  llmruntime.ModelRuntime
}

var _ component.Trigger = (*service)(nil)

// New borrows the published queue owner and constructs the business surfaces.
func New(cfg *config.Config) (component.Trigger, error) {
	queue, err := triggerruntime.Lookup(cfg)
	if err != nil {
		return nil, fmt.Errorf("create trigger component: %w", err)
	}
	models, err := llmruntime.Lookup(cfg)
	if err != nil {
		return nil, fmt.Errorf("create trigger component: %w", err)
	}
	run, err := conversation.New(cfg)
	if err != nil {
		return nil, fmt.Errorf("create trigger component: %w", err)
	}
	return &service{
		store:   db.NewTriggerStore(),
		agents:  db.NewAgentStore(),
		run:     run,
		runtime: queue,
		models:  models,
	}, nil
}

// Fire snapshots the agent's behavior and submits one assembled event. The
// behavior read happens before the queue lock is taken.
func (s *service) Fire(in dto.TriggerFire) {
	if s.runtime == nil || s.store == nil || (s.models != nil && !s.models.ChatReady()) {
		return
	}
	s.dispatch(s.runtime.Submit(in, s.behavior(in.AgentKey)))
}

// behavior loads and validates an agent's trigger policy, falling back to the
// safe defaults (serial / all / 5) on any error or unknown enum value.
func (s *service) behavior(agentKey string) dto.TriggerBehavior {
	b := dto.TriggerBehavior{RunMode: "serial", MergeMode: "all", MaxParallel: 5}
	if s.agents == nil {
		return b
	}
	a, err := s.agents.GetAgentByKey(agentKey)
	if err != nil || a == nil {
		return b
	}
	if a.TriggerRunMode == "parallel" {
		b.RunMode = "parallel"
	}
	switch a.TriggerMergeMode {
	case "by_task", "all", "none":
		b.MergeMode = a.TriggerMergeMode
	}
	b.MaxParallel = a.TriggerMaxParallel
	return b
}

// dispatch selects one run outside the queue lock. Restore the remaining
// events before starting the run so even a fast completion sees them in order.
func (s *service) dispatch(batch dto.TriggerBatch, finish func()) {
	for len(batch.Events) > 0 {
		run, rest := coalesce(batch.Events, batch.Behavior)
		if len(batch.Events) == 1 {
			go s.runOne(run, finish)
			return
		}
		next, release := s.runtime.Restore(run.AgentKey, rest)
		go s.runOne(run, finish)
		batch, finish = next, release
	}
}

func (s *service) runOne(run dto.TriggerFire, finish func()) {
	defer finish()
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[trigger] run for %s panicked: %v", run.AgentKey, r)
		}
		s.dispatch(s.runtime.Complete(run.AgentKey))
	}()
	if s.run == nil {
		log.Printf("[trigger] run for %s unavailable: conversation component is not initialized", run.AgentKey)
		return
	}
	if err := s.run.RunNew(run.AgentKey, run.Title, run.Message); err != nil {
		log.Printf("[trigger] create conversation for %s failed: %v", run.AgentKey, err)
	}
}
