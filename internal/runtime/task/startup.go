package task

import (
	"context"
	"errors"

	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/lifecycle"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	"github.com/Autumn-27/artex/internal/runtime/siderequest"
)

// ExecutionConfig supplies application resources once at startup. All mutable
// scheduling, loop and cancellation state is allocated inside the task package.
type ExecutionConfig struct {
	Context          context.Context
	Users            *lifecycle.Group
	Tasks            db.TaskStore
	Recovery         component.TaskRecovery
	Settings         component.Settings
	Intents          component.TaskIntents
	Interceptor      component.Intercept
	Events           *explorationruntime.Publisher
	Chat             ChatTurns
	Side             *siderequest.State
	DrainSide        func(context.Context, string) error
	RequestReconcile func(func())
	Models           Models
	Agents           Agents
}

// BindExecution publishes a single scheduler and engine for this application.
// Agent resolution is deferred until the model runtime is ready.
func BindExecution(cfg *config.Config, registry Registry, in ExecutionConfig) (Scheduler, func(), error) {
	if in.Tasks == nil || in.Users == nil || in.Events == nil || in.Settings == nil || in.RequestReconcile == nil ||
		in.Agents == nil || in.Models == nil || in.Side == nil {
		return nil, nil, errors.New("task execution resources are incomplete")
	}
	owner, _ := registry.(*taskRegistry)
	runs := newRuns()
	runs.Registry, runs.Users = owner, in.Users
	s := &scheduler{
		Context: in.Context, Runs: runs, Store: in.Tasks, Settings: in.Settings, Events: in.Events,
		Deadlines: &deadlines{Runs: runs, Store: in.Tasks},
	}
	s.initEngine(in)
	request := in.RequestReconcile
	release, err := bindExecution(cfg, owner, execution{
		Context: in.Context, Recovery: in.Recovery, Intents: in.Intents, Interceptor: in.Interceptor,
		Admission: s, Engine: s.engine, RequestReconcile: func() { request(s.Reconcile) },
		Drain:       drain{Chat: in.Chat, Runs: runs, SideQuestions: in.DrainSide},
		EvictAgents: in.Models.EvictTask, Goals: in.Agents.DecomposeGoals,
	})
	if err != nil {
		return nil, nil, err
	}
	return s, release, nil
}

func (s *scheduler) Engine() Engine   { return s.engine }
func (s *scheduler) WorkerCount() int { return s.Settings.Workers() }

// SetGoals completes startup after the goal component resolves the bound model.
func (s *scheduler) SetGoals(goals component.TaskGoals) { s.Goals = goals }
