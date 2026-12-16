package hosttool

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/internal/runtime/internal/taskstate"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

type spawnActions struct {
	TaskActions
	launch func(context.Context, dto.TaskSpawn) (string, error)
}

func (a spawnActions) Launch(ctx context.Context, in dto.TaskSpawn) (string, error) {
	return a.launch(ctx, in)
}

func TestSpawnTaskDecodesToolInputs(t *testing.T) {
	for _, profile := range []string{"9", `"9"`} {
		t.Run(profile, func(t *testing.T) {
			input := json.RawMessage(`{"description":"child","goal":"goal","parent_ref":"3","source_task_ids":["02"],"llm_profile_id":` + profile + `,"timeout_seconds":-1,"plan_heartbeat_seconds":15,"seed_first_intent":true}`)
			tools := Tasks{Actions: spawnActions{launch: func(ctx context.Context, in dto.TaskSpawn) (string, error) {
				require.Equal(t, dto.TaskSpawn{
					Description: "child", Goal: "goal", ParentRef: "3", SourceTaskIDs: []string{"02"},
					LLMProfileID: 9, TimeoutSeconds: -1, PlanHeartbeatSeconds: 15, SeedFirstIntent: true,
				}, in)
				return "7", nil
			}}}
			result, err := tools.toolSpawnTask().Call(t.Context(), input, nil)
			require.NoError(t, err)
			require.False(t, result.IsError)
			raw, err := json.Marshal(result)
			require.NoError(t, err)
			require.Contains(t, string(raw), "task created: 7")
		})
	}
}

func TestSpawnTaskForwardsValidationError(t *testing.T) {
	tools := Tasks{Actions: spawnActions{launch: func(context.Context, dto.TaskSpawn) (string, error) {
		return "", errors.New("invalid input")
	}}}
	result, err := tools.toolSpawnTask().Call(t.Context(), json.RawMessage(`{}`), nil)
	require.NoError(t, err)
	require.True(t, result.IsError)
	raw, err := json.Marshal(result)
	require.NoError(t, err)
	require.Contains(t, string(raw), "invalid input")
}

type toolEngine struct {
	taskruntime.Engine
	index    taskstate.Reader
	readyFor taskstate.Handle
}

func (e *toolEngine) Tasks() taskstate.Reader              { return e.index }
func (e *toolEngine) ReadyForTask(h taskstate.Handle) bool { return h == e.readyFor }
func (e *toolEngine) IsPaused(string) bool                 { return false }
func (e *toolEngine) Started(string) bool                  { return true }
func (e *toolEngine) LastActivity(string) int64            { return 0 }

func TestTaskToolsUseBoundEngineMembership(t *testing.T) {
	activities := mockdb.NewMockActivityStore(t)
	profiles := mockdb.NewMockLLMStore(t)
	tools := Tasks{Activities: activities, Profiles: profiles}
	require.Error(t, tools.Bind(nil))
	require.Error(t, tools.Bind(&toolEngine{}))
	index := &taskstate.Index{}
	engine := &toolEngine{index: index}
	require.NoError(t, tools.Bind(engine))
	activities.EXPECT().LastActivityAll().Return(nil, nil).Twice()
	profiles.EXPECT().ListProfiles().Return(nil, nil).Twice()
	list := tools.toolListTasks()
	check := func(status string) {
		t.Helper()
		result, err := list.Call(t.Context(), nil, nil)
		require.NoError(t, err)
		require.False(t, result.IsError)
		var rows []struct{ ID, Status string }
		require.NoError(t, json.Unmarshal([]byte(result.Flatten()), &rows))
		require.Len(t, rows, 1)
		require.Equal(t, "7", rows[0].ID)
		require.Equal(t, status, rows[0].Status)
	}
	info := dto.TaskInfo{ID: "7"}
	original := taskstate.NewHandle(info, dto.TaskLifecycle{}, dto.TaskLLMState{}, nil)
	engine.readyFor = original
	index.Write(func(w taskstate.Writer) { w.Put(original); w.SetActive("7") })
	check("running")
	result, err := tools.toolPauseTask().Call(t.Context(), json.RawMessage(`{"task_id":"active"}`), nil)
	require.NoError(t, err)
	require.True(t, result.IsError, "mutations require a literal ID")
	index.Forget("7", 7)
	replacement := taskstate.NewHandle(info, dto.TaskLifecycle{}, dto.TaskLLMState{}, nil)
	index.Write(func(w taskstate.Writer) { w.Put(replacement) })
	check("created")
}
