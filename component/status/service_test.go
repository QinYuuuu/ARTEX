package status

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	mocktraffic "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/store/traffic"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	trafficstore "github.com/Autumn-27/artex/builder/store/traffic"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	legacy "github.com/Autumn-27/artex/internal/compat/status"
	"github.com/stretchr/testify/require"
)

type testTask struct {
	info  legacy.TaskInfo
	state legacy.EngineState
}

func (t testTask) Info() legacy.TaskInfo     { return t.info }
func (t testTask) Ready() bool               { return t.state.Ready }
func (t testTask) State() legacy.EngineState { return t.state }

func TestHealthWithoutResources(t *testing.T) {
	out := (&service{version: "dev"}).Health(context.Background())
	require.True(t, out.OK)
	require.Equal(t, "artex", out.Service)
	require.Equal(t, "dev", out.Version)
}

func TestStatsWithoutTask(t *testing.T) {
	for _, id := range []string{"", "active", "missing"} {
		t.Run(id, func(t *testing.T) {
			assets := mockdb.NewMockAssetStore(t)
			assets.EXPECT().CountsByType().Return(map[string]int{"ip": 2, "app": 3}, nil).Once()
			traffic := mocktraffic.NewMockStore(t)
			traffic.EXPECT().Count().Return(0, errors.New("best effort")).Once()
			s := &service{assets: assets, traffic: func() trafficstore.Store { return traffic }, runtime: legacy.Bindings{
				ReadyFunc:       func() bool { return true },
				ResolveTaskFunc: func(got string) (legacy.Task, bool) { require.Equal(t, id, got); return nil, false },
			}}
			out, err := s.Stats(context.Background(), id)
			if id == "missing" {
				var app *apperrors.Error
				require.ErrorAs(t, err, &app)
				require.Equal(t, apperrors.NotFound, app.Kind)
				return
			}
			require.NoError(t, err)
			body, err := json.Marshal(out)
			require.NoError(t, err)
			require.JSONEq(t, `{"engine_mode":"idle","llm_configured":true,"traffic":0,"traffic_enabled":true,"assets":5,"asset_counts":{"ip":2,"app":3}}`, string(body))
		})
	}
}

func TestTaskEngineModes(t *testing.T) {
	old := time.Now().Unix() - 300
	for _, tc := range []struct {
		name             string
		state            legacy.EngineState
		intentState      string
		mode             string
		running, stalled bool
	}{
		{"idle with no work", legacy.EngineState{Ready: true, Started: true, LastActivity: old}, "done", "idle", true, false},
		{"exploring", legacy.EngineState{Ready: true, Started: true, ActiveCalls: 1, LastActivity: old}, "running", "exploring", true, false},
		{"stalled", legacy.EngineState{Ready: true, Started: true, LastActivity: old}, "running", "stalled", true, true},
		{"paused takes precedence", legacy.EngineState{Ready: true, Started: true, Paused: true, ActiveCalls: 1, LastActivity: old}, "running", "paused", false, false},
		{"not started", legacy.EngineState{Ready: true, LastActivity: old}, "running", "idle", false, false},
		{"no model", legacy.EngineState{Started: true, LastActivity: old}, "running", "idle", false, false},
		{"no heartbeat", legacy.EngineState{Ready: true, Started: true}, "running", "idle", true, false},
		{"recent heartbeat", legacy.EngineState{Ready: true, Started: true, LastActivity: time.Now().Unix()}, "running", "idle", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := mockdb.NewMockExplorationStore(t)
			store.EXPECT().Stats().Return(map[string]int{"goal": 2}, nil).Once()
			store.EXPECT().ListByKind(db.KindIntent, 100000).Return([]*db.Node{{State: tc.intentState}}, nil).Once()
			store.EXPECT().ListByKind(db.KindGoal, 10000).Return([]*db.Node{{State: "met"}, {State: "open"}}, nil).Once()
			s := &service{
				traffic: func() trafficstore.Store { return nil },
				store:   func(id int64) db.ExplorationStore { require.EqualValues(t, 17, id); return store },
				runtime: legacy.Bindings{
					ReadyFunc: func() bool { return true },
					ResolveTaskFunc: func(id string) (legacy.Task, bool) {
						require.Equal(t, "42", id)
						return testTask{info: legacy.TaskInfo{ID: "42", Description: "task", Goal: "goal", ExplorationID: 17}, state: tc.state}, true
					},
				},
			}
			out, err := s.Stats(context.Background(), "42")
			require.NoError(t, err)
			require.Equal(t, tc.state.Ready, out.LLMConfigured)
			require.Equal(t, tc.mode, out.EngineMode)
			require.Equal(t, tc.mode, out.ActiveTask.EngineMode)
			require.Equal(t, tc.running, out.ActiveTask.Running)
			require.Equal(t, tc.stalled, out.ActiveTask.Stalled)
			require.Equal(t, tc.state.Paused, out.ActiveTask.Paused)
			require.Equal(t, tc.state.ActiveCalls, out.ActiveTask.LLMInFlight)
			require.Equal(t, tc.state.LastActivity, out.ActiveTask.LastActivity)
			require.Equal(t, 2, out.ActiveTask.GoalsTotal)
			require.Equal(t, 1, out.ActiveTask.GoalsMet)
			require.Equal(t, "42", out.ActiveTask.ID)
			require.Equal(t, "task", out.ActiveTask.Description)
			require.Equal(t, "goal", out.ActiveTask.Goal)
			if tc.intentState == "running" {
				require.Equal(t, 1, out.ActiveTask.InFlight)
			} else {
				require.Zero(t, out.ActiveTask.InFlight)
			}
		})
	}
}

func TestStatsQueryFailuresPreserveNullAndOmission(t *testing.T) {
	failure := errors.New("query failed")
	assets := mockdb.NewMockAssetStore(t)
	assets.EXPECT().CountsByType().Return(nil, failure).Once()
	store := mockdb.NewMockExplorationStore(t)
	store.EXPECT().Stats().Return(nil, failure).Once()
	store.EXPECT().ListByKind(db.KindIntent, 100000).Return(nil, failure).Once()
	store.EXPECT().ListByKind(db.KindGoal, 10000).Return(nil, failure).Once()
	s := &service{assets: assets, traffic: func() trafficstore.Store { return nil }, store: func(int64) db.ExplorationStore { return store },
		runtime: legacy.Bindings{ReadyFunc: func() bool { return false }, ResolveTaskFunc: func(string) (legacy.Task, bool) { return testTask{info: legacy.TaskInfo{ID: "42"}}, true }},
	}
	out, err := s.Stats(context.Background(), "42")
	require.NoError(t, err)
	body, err := json.Marshal(out)
	require.NoError(t, err)
	require.JSONEq(t, `{"engine_mode":"idle","llm_configured":false,"exploration":null,"active_task":{"id":"42","description":"","goal":"","running":false,"paused":false,"engine_mode":"idle","in_flight":0,"llm_in_flight":0,"last_activity":0,"stalled":false,"goals_total":0,"goals_met":0}}`, string(body))
}
