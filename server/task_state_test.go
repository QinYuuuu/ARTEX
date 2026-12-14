package server

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestTaskFromPGOwnsRuntimeState(t *testing.T) {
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
	task := taskFromPG(row, nil, nil)
	info := task.Info()
	require.Equal(t, dto.TaskInfo{
		ID: "1", ExplorationID: 2, Description: "description", Goal: "goal", CreatedAt: at.Unix(),
		ParentRef: "parent", TimeoutSeconds: 300, PlanHeartbeatSeconds: 600, CoverageEnabled: true,
	}, info)
	state, model := task.state.SnapshotLifecycle(), task.TaskLLMState()
	require.Equal(t, "task", state.Name)
	require.Equal(t, "running", state.Status)
	require.True(t, state.Paused)
	require.True(t, state.Queued)
	require.Equal(t, "resume", state.QueueMode)
	require.Equal(t, "category", state.CategoryName)
	require.Equal(t, at.UnixNano(), state.QueuedAt)
	for _, value := range []int64{task.CreatedAt, state.PinnedAt, state.CompletedAt, state.FirstRunAt, state.DeadlineAt} {
		require.Equal(t, at.Unix(), value)
	}
	require.EqualValues(t, 7, *state.CategoryID)
	require.Equal(t, []int64{3}, state.SourceTaskIDs)
	require.Equal(t, []int64{4}, state.CompanyIDs)
	require.Equal(t, taskruntime.LLMState{
		ProfileID: &profile, ActiveID: &active, ProfileIDs: []int64{8, 9},
		ChainRevision: 10, FailoverState: "ready", FailoverReason: "reason",
	}, model)
	// Mutating the persistence record must not change the live owner.
	row.Description, row.Goal, row.TimeoutSeconds = "edited", "edited", 1
	require.Equal(t, info, task.Info())
	category, profile, active = 99, 99, 99
	row.SourceTaskIDs[0], row.CompanyIDs[0], row.LLMProfileIDs[0] = 99, 99, 99
	require.Equal(t, state, task.state.SnapshotLifecycle())
	require.Equal(t, model, task.TaskLLMState())

	// Runtime snapshots do not share mutable state or persistence values.
	snapshot := task.Snapshot()
	require.Equal(t, "running", snapshot.Lifecycle.Status)
	require.Equal(t, []int64{3}, snapshot.Lifecycle.SourceTaskIDs)
	*snapshot.Lifecycle.CategoryID, *snapshot.LLM.ProfileID, *snapshot.LLM.ActiveID = 99, 99, 99
	snapshot.Lifecycle.CompanyIDs[0], snapshot.LLM.ProfileIDs[0] = 99, 99
	require.Equal(t, state, task.state.SnapshotLifecycle())
	require.Equal(t, model, task.TaskLLMState())
}

func TestTaskInfoAndReadSnapshotsNeedNoStore(t *testing.T) {
	task := taskWithLifecycleForTest(&Task{TaskInfo: dto.TaskInfo{
		ID: "7", ExplorationID: 70, Description: "description", Goal: "goal", CreatedAt: 100,
		ParentRef: "1", TimeoutSeconds: 300, PlanHeartbeatSeconds: 600, CoverageEnabled: true,
	}}, taskruntime.LifecycleSnapshot{SourceTaskIDs: []int64{3}})
	registry := registryForTest(map[string]*Task{"7": task}, "7")
	source, ok := registry.ReportSource("active")
	require.True(t, ok)
	require.Equal(t, dto.TaskReportSource{ExplorationID: 70, Description: "description", Goal: "goal"}, source)
	exploration, ok := registry.ResolveExplorationTask("active")
	require.True(t, ok)
	require.Equal(t, dto.ExplorationTask{ID: "7", ExplorationID: 70, Description: "description", SourceTaskIDs: []int64{3}}, exploration)
	exploration.SourceTaskIDs[0] = 99
	info := task.Info()
	info.Description = "edited"
	require.Equal(t, "description", task.Snapshot().Info.Description)
	require.Equal(t, []int64{3}, task.Snapshot().Lifecycle.SourceTaskIDs)

	// Embedding the value type preserves the legacy task JSON and excludes handles.
	raw, err := json.Marshal(task)
	require.NoError(t, err)
	require.JSONEq(t, `{"id":"7","exploration_id":70,"description":"description","goal":"goal",
		"created_at":100,"parent_ref":"1","timeout_seconds":300,"plan_heartbeat_seconds":600,"coverage_enabled":true}`, string(raw))
}

type taskStateAdmissionStore struct {
	taskruntime.LifecycleStore
	commit func() (taskruntime.AdmissionCommit, error)
}

func (s taskStateAdmissionStore) ApplyAdmission(string, string, string, bool, string, bool) (taskruntime.AdmissionCommit, error) {
	return s.commit()
}

func TestTaskRuntimeStatePublishesOnlyAfterCommit(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "failure"}[fail], func(t *testing.T) {
			before := taskruntime.LifecycleSnapshot{Name: "task", Status: "created", SourceTaskIDs: []int64{3}}
			task := taskWithLifecycleForTest(&Task{TaskInfo: dto.TaskInfo{ID: "7"}}, before)
			registry := registryForTest(map[string]*Task{"7": task}, "7")
			queuedAt := time.Unix(1_700_000_000, 123_456_789)
			commitErr := errors.New("commit failed")
			store := taskStateAdmissionStore{commit: func() (taskruntime.AdmissionCommit, error) {
				require.Equal(t, before, task.state.SnapshotLifecycle(), "live state must remain unchanged until commit succeeds")
				if fail {
					return taskruntime.AdmissionCommit{}, commitErr
				}
				return taskruntime.AdmissionCommit{QueuedAt: &queuedAt, QueueMode: "bootstrap"}, nil
			}}
			err := taskruntime.ApplyAdmission(registry, store, "7", "created", "running", true, "bootstrap", false)
			if fail {
				require.ErrorIs(t, err, commitErr)
				require.Equal(t, before, task.state.SnapshotLifecycle())
				return
			}
			require.NoError(t, err)
			want := before
			want.Status, want.Queued, want.QueueMode, want.QueuedAt = "running", true, "bootstrap", queuedAt.UnixNano()
			require.Equal(t, want, task.state.SnapshotLifecycle())
			require.Equal(t, queuedAt, task.Lifecycle().QueuedAt)
		})
	}
}
