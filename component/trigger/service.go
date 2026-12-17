// Package trigger evaluates conditions, advances watermarks and submits events
// with the agent's current scheduling policy.
package trigger

import (
	"fmt"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	triggerruntime "github.com/Autumn-27/artex/internal/runtime/trigger"
)

type service struct {
	store   db.TriggerStore
	agents  db.AgentStore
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
	return &service{
		store:   db.NewTriggerStore(),
		agents:  db.NewAgentStore(),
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
	s.runtime.Submit(in, s.behavior(in.AgentKey))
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
