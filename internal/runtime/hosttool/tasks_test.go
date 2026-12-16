package hosttool

import (
	"encoding/json"
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/internal/runtime/internal/taskstate"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestSpawnTaskDecodesToolInputs(t *testing.T) {
	for _, profile := range []string{"9", `"9"`} {
		t.Run(profile, func(t *testing.T) {
			input := json.RawMessage(`{"description":"child","goal":"goal","parent_ref":"3","source_task_ids":["02"],"llm_profile_id":` + profile + `,"timeout_seconds":-1,"plan_heartbeat_seconds":15,"seed_first_intent":true}`)
			registry := mockruntime.NewMockTaskRegistry(t)
			models := mockruntime.NewMockModelRuntime(t)
			tools := Tasks{lookup: func() (taskBinding, error) {
				return taskBinding{registry: registry, models: models}, nil
			}}
			models.EXPECT().LoadProfileConfig(int64(9)).Return(dto.ModelConfig{}, true).Once()
			registry.EXPECT().Exists("2").Return(true).Once()
			registry.EXPECT().CreateAndLaunch(dto.TaskCreation{
				Description: "child", Goal: "goal", ParentRef: "3", Spawned: true, SeedFirstIntent: true,
				Options: dto.TaskCreateOptions{SourceTaskIDs: []int64{2}, LLMProfileIDs: []int64{9}, PlanHeartbeatSeconds: 15},
			}).Return(taskruntime.TaskSnapshot{Info: dto.TaskInfo{ID: "7"}}, nil).Once()
			result, err := tools.toolSpawnTask().Call(t.Context(), input, nil)
			require.NoError(t, err)
			require.False(t, result.IsError)
			raw, err := json.Marshal(result)
			require.NoError(t, err)
			require.Contains(t, string(raw), "task created: 7")
		})
	}
}

func TestSpawnTaskForwardsBindingError(t *testing.T) {
	tools := Tasks{lookup: func() (taskBinding, error) {
		return taskBinding{}, errors.New("not bound")
	}}
	result, err := tools.toolSpawnTask().Call(t.Context(), json.RawMessage(`{}`), nil)
	require.NoError(t, err)
	require.True(t, result.IsError)
	raw, err := json.Marshal(result)
	require.NoError(t, err)
	require.Contains(t, string(raw), "not bound")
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

func TestPauseToolUsesOrchestratorCauseAndPreservesConflicts(t *testing.T) {
	scheduler := mockruntime.NewMockTaskScheduler(t)
	index := &taskstate.Index{}
	index.Write(func(w taskstate.Writer) {
		w.Put(taskstate.NewHandle(dto.TaskInfo{ID: "7"}, dto.TaskLifecycle{}, dto.TaskLLMState{}, nil))
	})
	tools := Tasks{runtime: &toolEngine{index: index}, lookup: func() (taskBinding, error) {
		return taskBinding{scheduler: scheduler}, nil
	}}
	for _, tc := range []struct {
		err     error
		message string
	}{
		{taskruntime.ErrTaskAlreadyPaused, "任务已经暂停"},
		{taskruntime.ErrTaskTerminal, "终态任务不能执行暂停"},
		{errors.New("pause failed"), "pause failed"},
		{nil, "task paused: 7"},
	} {
		scheduler.EXPECT().CommitPause("7", taskruntime.PauseByOrchestrator).Return(tc.err).Once()
		result, err := tools.toolPauseTask().Call(t.Context(), json.RawMessage(`{"task_id":"7"}`), nil)
		require.NoError(t, err)
		require.Equal(t, tc.err != nil, result.IsError)
		require.Contains(t, result.Flatten(), tc.message)
	}
}
