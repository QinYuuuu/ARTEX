package tasks

import (
	"errors"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestRecoveryReturnsDetachedTaskState(t *testing.T) {
	at := time.Unix(1_700_000_000, 123_456_789)
	category, profile, active := int64(7), int64(8), int64(9)
	row := &db.Task{
		ID: 1, ExplorationID: 2, Name: "task", Description: "description", Goal: "goal",
		ParentRef: "parent", TimeoutSeconds: 300, PlanHeartbeatSeconds: 600, CoverageEnabled: true,
		CreatedAt: at, PinnedAt: &at, CategoryID: &category, CategoryName: "category",
		Status: "running", Paused: true, Queued: true, QueuedAt: &at, QueueMode: "resume",
		CompletedAt: &at, FirstRunAt: &at, DeadlineAt: &at,
		SourceTaskIDs: []int64{3}, CompanyIDs: []int64{4},
		LLMProfileID: &profile, ActiveLLMProfileID: &active, LLMProfileIDs: []int64{8, 9},
		LLMChainRevision: 10, LLMFailoverState: "ready", LLMFailoverReason: "reason",
	}
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().ListTasks().Return([]*db.Task{row, {ID: 2}}, nil).Once()
	states, err := (&recovery{tasks: store}).ListTasks()
	require.NoError(t, err)
	require.Len(t, states, 2)
	require.Equal(t, "2", states[1].Info.ID)
	require.Equal(t, dto.TaskLifecycle{}, states[1].Lifecycle)
	require.Equal(t, dto.TaskLLMState{}, states[1].LLM)
	info := states[0].Info
	require.Equal(t, dto.TaskInfo{
		ID: "1", ExplorationID: 2, Description: "description", Goal: "goal", CreatedAt: at.Unix(),
		ParentRef: "parent", TimeoutSeconds: 300, PlanHeartbeatSeconds: 600, CoverageEnabled: true,
	}, info)
	state, model := states[0].Lifecycle, states[0].LLM
	require.Equal(t, "task", state.Name)
	require.Equal(t, "running", state.Status)
	require.True(t, state.Paused)
	require.True(t, state.Queued)
	require.Equal(t, "resume", state.QueueMode)
	require.Equal(t, "category", state.CategoryName)
	require.Equal(t, at.UnixNano(), state.QueuedAt)
	for _, value := range []int64{info.CreatedAt, state.PinnedAt, state.CompletedAt, state.FirstRunAt, state.DeadlineAt} {
		require.Equal(t, at.Unix(), value)
	}
	require.EqualValues(t, 7, *state.CategoryID)
	require.Equal(t, []int64{3}, state.SourceTaskIDs)
	require.Equal(t, []int64{4}, state.CompanyIDs)
	require.Equal(t, dto.TaskLLMState{
		ProfileID: &profile, ActiveID: &active, ProfileIDs: []int64{8, 9},
		ChainRevision: 10, FailoverState: "ready", FailoverReason: "reason",
	}, model)
	// The component's result must not share mutable fields with the row.
	category, profile, active = 99, 99, 99
	row.SourceTaskIDs[0], row.CompanyIDs[0], row.LLMProfileIDs[0] = 99, 99, 99
	require.EqualValues(t, 7, *state.CategoryID)
	require.EqualValues(t, 8, *model.ProfileID)
	require.EqualValues(t, 9, *model.ActiveID)
	require.Equal(t, []int64{3}, state.SourceTaskIDs)
	require.Equal(t, []int64{4}, state.CompanyIDs)
	require.Equal(t, []int64{8, 9}, model.ProfileIDs)
}

func TestRecoveryDiscardsPartialRead(t *testing.T) {
	store := mockdb.NewMockTaskStore(t)
	failure := errors.New("read failed")
	store.EXPECT().ListTasks().Return([]*db.Task{{ID: 1}}, failure).Once()
	states, err := (&recovery{tasks: store}).ListTasks()
	require.ErrorIs(t, err, failure)
	require.Nil(t, states)
}
