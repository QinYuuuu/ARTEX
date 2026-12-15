// Package status owns service health and live statistics result assembly.
package status

import (
	"context"
	"time"

	"github.com/Autumn-27/artex/builder/store/database/sqlite"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	trafficruntime "github.com/Autumn-27/artex/internal/runtime/traffic"
)

type service struct {
	version string
	runtime taskruntime.TaskReader
	traffic sqlite.ExchangeReader
	assets  db.AssetStore
	store   db.ExplorationNodeStore
}

func New(cfg *config.Config, version string) (component.Status, error) {
	_, runtime, err := taskruntime.LookupQueries(cfg)
	if err != nil {
		return nil, err
	}
	traffic, err := trafficruntime.Lookup(cfg)
	if err != nil {
		return nil, err
	}
	s := &service{
		version: version, runtime: runtime,
		store:  db.NewExplorationNodeStore(),
		assets: db.NewAssetStore(),
	}
	if traffic.Recorder != nil {
		s.traffic = traffic.Recorder.Exchanges()
	}
	return s, nil
}

func (s *service) Health(context.Context) dto.Health {
	return dto.Health{OK: true, Service: "artex", Version: s.version}
}

func (s *service) Stats(_ context.Context, taskID string) (dto.StatusStats, error) {
	out := dto.StatusStats{EngineMode: "idle", LLMConfigured: s.runtime.Ready()}
	if traffic := s.traffic; traffic != nil {
		count, _ := traffic.Count()
		out.Traffic, out.TrafficEnabled = &count, true
	}
	if s.assets != nil {
		if counts, err := s.assets.CountsByType(); err == nil {
			total := 0
			for _, n := range counts {
				total += n
			}
			out.Assets, out.AssetCounts = &total, &counts
		}
	}
	task, ok := s.runtime.ResolveTask(taskID)
	if !ok {
		if taskID != "" && taskID != "active" {
			return out, apperrors.New(apperrors.NotFound, "task not found")
		}
		return out, nil
	}
	out.LLMConfigured = task.Ready()
	info := task.Info()
	stats, _ := s.store.Stats(info.ExplorationID)
	out.Exploration = &stats
	intents, _ := s.store.ListByKind(info.ExplorationID, db.KindIntent, 100000)
	inFlight := 0
	for _, intent := range intents {
		if intent.State == "running" {
			inFlight++
		}
	}
	goals, _ := s.store.ListByKind(info.ExplorationID, db.KindGoal, 10000)
	goalsMet := 0
	for _, goal := range goals {
		if goal.State == "met" {
			goalsMet++
		}
	}
	state := task.State()
	running := state.Ready && state.Started && !state.Paused
	// An event-driven engine with no work is healthy idle. A running intent
	// without a model call can be stalled after 120 seconds of inactivity.
	stalled := running && state.ActiveCalls == 0 && inFlight > 0 && state.LastActivity > 0 && time.Now().Unix()-state.LastActivity > 120
	switch {
	case state.Paused:
		out.EngineMode = "paused"
	case stalled:
		out.EngineMode = "stalled"
	case running && state.ActiveCalls > 0:
		out.EngineMode = "exploring"
	}
	out.ActiveTask = &dto.StatusTask{
		ID: info.ID, Description: info.Description, Goal: info.Goal,
		Running: running, Paused: state.Paused, EngineMode: out.EngineMode,
		InFlight: inFlight, LLMInFlight: state.ActiveCalls, LastActivity: state.LastActivity,
		Stalled: stalled, GoalsTotal: len(goals), GoalsMet: goalsMet,
	}
	return out, nil
}
