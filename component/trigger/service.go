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

// agentReader is the narrow agent-config surface needed for behavior snapshots.
type agentReader interface {
	GetAgentByKey(key string) (*db.Agent, error)
}

// queue is the runtime surface the component submits fires to.
type queue interface {
	Submit(agentKey string, behavior triggerruntime.Behavior, run triggerruntime.Run, policy triggerruntime.Policy)
}

type service struct {
	store   db.TriggerStore
	agents  agentReader
	run     component.Conversation
	runtime queue
	models  llmruntime.ModelRuntime
}

var _ component.Trigger = (*service)(nil)
var _ triggerruntime.Policy = (*service)(nil)

// New borrows the published queue owner and constructs the business surfaces.
func New(cfg *config.Config) (component.Trigger, error) {
	state, err := triggerruntime.Lookup(cfg)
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
		runtime: state,
		models:  models,
	}, nil
}

// Fire snapshots the agent's behavior and submits one assembled event. The
// behavior read happens before the queue lock is taken.
func (s *service) Fire(in dto.TriggerFire) {
	if s.runtime == nil || s.store == nil || (s.models != nil && !s.models.ChatReady()) {
		return
	}
	s.runtime.Submit(in.AgentKey, s.behavior(in.AgentKey), triggerruntime.Run{
		AgentKey:  in.AgentKey,
		Title:     in.Title,
		Message:   in.Message,
		TaskID:    in.TaskID,
		TaskDesc:  in.TaskDesc,
		TaskGoal:  in.TaskGoal,
		Mergeable: in.Mergeable,
	}, s)
}

// behavior loads and validates an agent's trigger policy, falling back to the
// safe defaults (serial / all / 5) on any error or unknown enum value.
func (s *service) behavior(agentKey string) triggerruntime.Behavior {
	b := triggerruntime.Behavior{RunMode: "serial", MergeMode: "all", MaxParallel: 5}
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

// Execute delegates the new conversation, its user record and the synchronous
// turn to the conversation component, which keeps that path in one place.
func (s *service) Execute(run triggerruntime.Run) {
	if s.run == nil {
		log.Printf("[trigger] run for %s unavailable: conversation component is not initialized", run.AgentKey)
		return
	}
	if err := s.run.RunNew(run.AgentKey, run.Title, run.Message); err != nil {
		log.Printf("[trigger] create conversation for %s failed: %v", run.AgentKey, err)
	}
}
