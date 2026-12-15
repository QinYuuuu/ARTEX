package tasks

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestTaskSnapshotEmptyJSONContract(t *testing.T) {
	out := fromSnapshot(taskruntime.TaskSnapshot{Info: dto.TaskInfo{ID: "7"}, Status: "created"})
	raw, err := json.Marshal(out)
	require.NoError(t, err)
	require.JSONEq(t, fmt.Sprintf(`{
		"id":"7","exploration_id":0,"name":"","pinned":false,
		"description":"","goal":"","status":"created","created_at":%q,"created_unix":0,
		"completed_at":"","completed_unix":0,"last_activity_unix":0,"paused":false,"queued":false,
		"tokens":{"input_tokens":0,"output_tokens":0,"cache_read_tokens":0,"cache_write_tokens":0},
		"goals_total":0,"goals_met":0,"in_flight":0,
		"findings":{"critical":0,"high":0,"medium":0,"low":0},
		"llm_profile_ids":[],"llm_failover_state":"","source_task_ids":[],"company_ids":null,"coverage_enabled":false
	}`, time.Unix(0, 0).Format(time.RFC3339)), string(raw))
}

func TestTaskCreateListAndGetAssembleSameSnapshot(t *testing.T) {
	created := time.Date(2026, 12, 14, 10, 20, 30, 0, time.Local)
	completed := created.Add(time.Hour)
	category, profile, active := int64(3), int64(4), int64(5)
	snapshot := taskruntime.TaskSnapshot{
		Info: dto.TaskInfo{
			ID: "7", ExplorationID: 70, Description: "description", Goal: "goal", CreatedAt: created.Unix(),
			CoverageEnabled: true, ParentRef: "1", TimeoutSeconds: 300, PlanHeartbeatSeconds: 600,
		},
		Lifecycle: taskruntime.LifecycleSnapshot{
			Name: "task", CategoryID: &category, CategoryName: "category", PinnedAt: created.Unix(),
			Status: "running", Paused: true, Queued: true, QueuedAt: created.UnixNano(),
			CompletedAt: completed.Unix(), SourceTaskIDs: []int64{1, 9007199254740993}, CompanyIDs: []int64{2},
		},
		LLM: taskruntime.LLMState{
			ProfileID: &profile, ActiveID: &active, ProfileIDs: []int64{4, 5},
			FailoverState: "ready", FailoverReason: "reason", ChainRevision: 9,
		},
		Status: "queued",
	}
	want := fmt.Sprintf(`{
		"id":"7","exploration_id":70,"name":"task","category_id":3,"category_name":"category",
		"pinned":true,"pinned_at":%q,"description":"description","goal":"goal","status":"queued",
		"created_at":%q,"created_unix":%d,"completed_at":%q,"completed_unix":%d,
		"last_activity_unix":0,"paused":true,"queued":true,
		"tokens":{"input_tokens":0,"output_tokens":0,"cache_read_tokens":0,"cache_write_tokens":0},
		"goals_total":0,"goals_met":0,"in_flight":0,
		"findings":{"critical":0,"high":0,"medium":0,"low":0},
		"llm_profile_id":4,"active_llm_profile_id":5,"llm_profile_ids":[4,5],"llm_failover_state":"ready","llm_failover_reason":"reason",
		"source_task_ids":["1","9007199254740993"],"company_ids":[2],"coverage_enabled":true
	}`, created.Format(time.RFC3339), created.Format(time.RFC3339), created.Unix(), completed.Format(time.RFC3339), completed.Unix())

	for _, operation := range []string{"create", "list", "get"} {
		t.Run(operation, func(t *testing.T) {
			registry := mockruntime.NewMockTaskRegistry(t)
			queries := mockruntime.NewMockTaskReader(t)
			store := mockdb.NewMockTaskStore(t)
			archives := mockdb.NewMockTaskArchiveStore(t)
			s := &service{registry: registry, queries: queries, tasks: store, archives: archives}
			var out *dto.Task
			var err error
			switch operation {
			case "create":
				expectCreation(t, registry, "", false, createdTaskForTest(t, snapshot))
				store.EXPECT().CreateTaskWithOptions("description", "", db.TaskCreateOptions{}).Return(&db.Task{ID: 7}, nil).Once()
				out, err = s.Create(t.Context(), dto.TaskCreate{Description: "description"})
			case "get":
				queries.EXPECT().Get("7").Return(&snapshot).Once()
				archives.EXPECT().TaskArchiveBlockers().Return(nil, nil).Once()
				out, err = s.Get(t.Context(), "7")
			case "list":
				registry.EXPECT().ActiveID().Return("7").Once()
				queries.EXPECT().List().Return([]taskruntime.TaskSnapshot{snapshot}).Once()
				queries.EXPECT().LastActivity("7").Return(0).Once()
				store.EXPECT().TaskListMetricsAll().Return(nil, nil).Once()
				archives.EXPECT().TaskArchiveBlockers().Return(nil, nil).Once()
				var list dto.TaskList
				list, err = s.List(t.Context())
				require.Len(t, list.Tasks, 1)
				out = &list.Tasks[0]
			}
			require.NoError(t, err)
			raw, err := json.Marshal(out)
			require.NoError(t, err)
			require.JSONEq(t, want, string(raw))

			// A caller may edit its result without changing the runtime snapshot.
			*out.CategoryID, *out.LLMProfileID, *out.ActiveLLMProfileID = 99, 99, 99
			out.CompanyIDs[0], out.LLMProfileIDs[0], out.SourceTaskIDs[0] = 99, 99, "99"
			require.EqualValues(t, 3, *snapshot.Lifecycle.CategoryID)
			require.EqualValues(t, 4, *snapshot.LLM.ProfileID)
			require.EqualValues(t, 5, *snapshot.LLM.ActiveID)
			require.Equal(t, []int64{2}, snapshot.Lifecycle.CompanyIDs)
			require.Equal(t, []int64{4, 5}, snapshot.LLM.ProfileIDs)
			require.Equal(t, []int64{1, 9007199254740993}, snapshot.Lifecycle.SourceTaskIDs)
		})
	}
}
