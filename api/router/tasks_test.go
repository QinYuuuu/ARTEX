package router

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	taskhandler "github.com/Autumn-27/artex/api/handler/tasks"
	"github.com/Autumn-27/artex/api/middleware"
	authbuilder "github.com/Autumn-27/artex/builder/auth"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	legacy "github.com/Autumn-27/artex/internal/compat/tasks"
	"github.com/stretchr/testify/require"
)

func taskAPI(t *testing.T, pg *db.DB, runtime legacy.Bindings) (http.Handler, string) {
	t.Helper()
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := legacydb.Register(cfg, pg)
	require.NoError(t, err)
	t.Cleanup(release)
	release, err = legacy.Register(cfg, runtime)
	require.NoError(t, err)
	t.Cleanup(release)
	h, err := taskhandler.New(cfg)
	require.NoError(t, err)
	mux := http.NewServeMux()
	registerTaskRoutes(mux, h)
	key := []byte("tasks-query-test-key")
	token, err := authbuilder.Sign(key)
	require.NoError(t, err)
	return middleware.CORS(middleware.RequireAuth(key, mux)), token
}

func emptyTaskRuntime() legacy.Bindings {
	return legacy.Bindings{
		ActiveIDFunc:         func() string { return "" },
		ListFunc:             func() []dto.Task { return nil },
		GetFunc:              func(string) *dto.Task { return nil },
		LastActivityFunc:     func(string) int64 { return 0 },
		UpdateMetadataFunc:   func(string, dto.TaskMetadataPatch) (*dto.Task, error) { panic("unexpected write") },
		ValidateProfilesFunc: func([]int64) error { return nil },
		TaskExistsFunc:       func(string) bool { return false },
		CreateTaskFunc:       func(context.Context, dto.TaskCreate) (dto.Task, error) { panic("unexpected write") },
		DeleteTaskFunc: func(context.Context, string, dto.TaskDeleteOptions) (dto.TaskDeleteResult, error) {
			panic("unexpected write")
		},
		SetTaskCategoryFunc: func(context.Context, string, *int64) (*dto.TaskCategory, error) { panic("unexpected write") },
		SetTasksCategoryFunc: func(context.Context, []string, *int64) (map[string]bool, *dto.TaskCategory, error) {
			panic("unexpected write")
		},
		BeginOperationFunc: func(string) (func(), bool) { return func() {}, true },
		ControlTaskFunc:    func(string, string) (dto.TaskControlResult, error) { panic("unexpected write") },
		ControlIntentFunc: func(context.Context, string, int64, string, string, string) (dto.IntentControlResult, error) {
			panic("unexpected write")
		},
		RerunIntentFunc:  func(context.Context, string, int64) (dto.IntentRerunResult, error) { panic("unexpected write") },
		RerunBlockedFunc: func(context.Context, string) (dto.IntentRerunResult, error) { panic("unexpected write") },
		SendWorkerMessageFunc: func(context.Context, string, int64, string, string) (dto.WorkerMessageResult, error) {
			panic("unexpected write")
		},
		TaskWorkFunc:   func(string) (dto.TaskWorkContext, bool) { return dto.TaskWorkContext{}, false },
		NotifyTaskFunc: func(string) {},
		ListGoalsFunc:  func(string) ([]dto.Goal, error) { return nil, nil },
		AddGoalFunc:    func(string, string, string) (dto.Goal, error) { return dto.Goal{}, nil },
		EditGoalFunc:   func(string, int64, string, string) (dto.Goal, error) { return dto.Goal{}, nil },
		DeleteGoalFunc: func(string, int64) error { return nil },
		ListConstraintsFunc: func(string) ([]dto.Constraint, error) {
			return nil, nil
		},
		AddConstraintFunc: func(string, string, string) (dto.Constraint, error) {
			return dto.Constraint{}, nil
		},
		EditConstraintFunc: func(string, int64, string, string) (dto.Constraint, error) {
			return dto.Constraint{}, nil
		},
		DeleteConstraintFunc: func(string, int64) error { return nil },
		ReplaceLLMFunc: func(context.Context, string, []int64, int64) (dto.TaskLLMUpdateResult, error) {
			return dto.TaskLLMUpdateResult{}, nil
		},
		ResolveLLMFunc: func(string) (dto.TaskLLMRoles, error) { return dto.TaskLLMRoles{}, nil },
	}
}

func TestTaskRoutesWithoutDatabase(t *testing.T) {
	api, token := taskAPI(t, nil, emptyTaskRuntime())
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/api/tasks", "", 200}, {"GET", "/api/tasks/7", "", 404}, {"PATCH", "/api/tasks/7", "{", 404},
	} {
		require.Equal(t, 401, visibilityRequest(api, "", tc.method, tc.path, tc.body).Code)
		w := visibilityRequest(api, token, tc.method, tc.path, tc.body)
		require.Equal(t, tc.status, w.Code, w.Body.String())
		require.Equal(t, "application/json", w.Header().Get("Content-Type"))
		require.Equal(t, 405, visibilityRequest(api, token, "TRACE", tc.path, "").Code)
	}
	require.JSONEq(t, `{"tasks":[],"active":""}`, visibilityRequest(api, token, "GET", "/api/tasks", "").Body.String())
}

func TestTaskCategoryRoutesPostgres(t *testing.T) {
	pg := tests.InitTestDB(t)
	tasks := db.NewTaskStoreWithDB(pg)
	categories := db.NewTaskCategoryStoreWithDB(pg)
	first, err := tasks.CreateTaskWithOptions("first", "", db.TaskCreateOptions{})
	require.NoError(t, err)
	second, err := tasks.CreateTaskWithOptions("second", "", db.TaskCreateOptions{})
	require.NoError(t, err)
	category, err := categories.Create(t.Context(), "Route category")
	require.NoError(t, err)
	firstID := strconv.FormatInt(first.ID, 10)
	secondID := strconv.FormatInt(second.ID, 10)

	current := map[string]dto.Task{
		firstID:  {ID: firstID, ExplorationID: first.ExplorationID, LLMProfileIDs: []int64{}, SourceTaskIDs: []string{}},
		secondID: {ID: secondID, ExplorationID: second.ExplorationID, LLMProfileIDs: []int64{}, SourceTaskIDs: []string{}},
	}
	runtime := emptyTaskRuntime()
	runtime.TaskExistsFunc = func(id string) bool { _, ok := current[id]; return ok }
	runtime.GetFunc = func(id string) *dto.Task {
		task, ok := current[id]
		if !ok {
			return nil
		}
		copy := task
		return &copy
	}
	runtime.SetTaskCategoryFunc = func(ctx context.Context, id string, categoryID *int64) (*dto.TaskCategory, error) {
		taskID, _ := strconv.ParseInt(id, 10, 64)
		moved, err := categories.SetTask(ctx, taskID, categoryID)
		if err != nil {
			return nil, err
		}
		task := current[id]
		task.CategoryID, task.CategoryName = categoryID, ""
		if moved != nil {
			task.CategoryName = moved.Name
		}
		current[id] = task
		return taskCategoryDTOForTest(moved), nil
	}
	runtime.SetTasksCategoryFunc = func(ctx context.Context, ids []string, categoryID *int64) (map[string]bool, *dto.TaskCategory, error) {
		numeric := make([]int64, 0, len(ids))
		for _, id := range ids {
			taskID, _ := strconv.ParseInt(id, 10, 64)
			numeric = append(numeric, taskID)
		}
		updated, moved, err := categories.SetTasks(ctx, numeric, categoryID)
		if err != nil {
			return nil, nil, err
		}
		out := make(map[string]bool, len(updated))
		for _, taskID := range updated {
			key := strconv.FormatInt(taskID, 10)
			out[key] = true
			task := current[key]
			task.CategoryID, task.CategoryName = categoryID, ""
			if moved != nil {
				task.CategoryName = moved.Name
			}
			current[key] = task
		}
		return out, taskCategoryDTOForTest(moved), nil
	}
	api, token := taskAPI(t, pg, runtime)
	call := func(method, path, body string, want int) string {
		t.Helper()
		w := visibilityRequest(api, token, method, path, body)
		require.Equal(t, want, w.Code, w.Body.String())
		return w.Body.String()
	}

	body := call("PATCH", "/api/tasks/"+firstID+"/category", `{"category_id":`+strconv.FormatInt(category.ID, 10)+`}`, 200)
	require.Contains(t, body, `"category_name":"Route category"`)
	persisted, err := tasks.GetTask(first.ID)
	require.NoError(t, err)
	require.NotNil(t, persisted.CategoryID)
	require.Equal(t, category.ID, *persisted.CategoryID)

	batch := call("POST", "/api/tasks/category/batch", `{"task_ids":["`+firstID+`","`+secondID+`"],"category_id":null}`, 200)
	require.JSONEq(t, `{"items":[{"id":"`+firstID+`","ok":true},{"id":"`+secondID+`","ok":true}],"category":null}`, batch)
	persisted, err = tasks.GetTask(first.ID)
	require.NoError(t, err)
	require.Nil(t, persisted.CategoryID)
	call("POST", "/api/tasks/category/batch", `{"task_ids":["`+firstID+`"],"category_id":0}`, 400)
	call("POST", "/api/tasks/category/batch", `{"task_ids":[],"category_id":null}`, 400)
}

func taskCategoryDTOForTest(in *db.TaskCategory) *dto.TaskCategory {
	if in == nil {
		return nil
	}
	return &dto.TaskCategory{ID: in.ID, Name: in.Name, TaskCount: in.TaskCount, CreatedAt: in.CreatedAt, UpdatedAt: in.UpdatedAt}
}

func TestTaskQueryAndMetadataRoutesPostgres(t *testing.T) {
	pg := tests.InitTestDB(t)
	store := db.NewTaskStoreWithDB(pg)
	record, err := store.CreateTaskWithOptions("metadata fixture", "", db.TaskCreateOptions{})
	require.NoError(t, err)
	id := strconv.FormatInt(record.ID, 10)
	current := dto.Task{ID: id, ExplorationID: record.ExplorationID, Status: "created", LLMProfileIDs: []int64{}, SourceTaskIDs: []string{}}
	runtime := emptyTaskRuntime()
	runtime.ActiveIDFunc = func() string { return id }
	runtime.ListFunc = func() []dto.Task { return []dto.Task{current} }
	runtime.GetFunc = func(key string) *dto.Task {
		if key != id {
			return nil
		}
		copy := current
		return &copy
	}
	runtime.LastActivityFunc = func(string) int64 { return 123 }
	runtime.UpdateMetadataFunc = func(key string, p dto.TaskMetadataPatch) (*dto.Task, error) {
		updated, err := store.UpdateTask(record.ID, db.TaskPatch{Name: p.Name, Pinned: p.Pinned})
		if err != nil {
			return nil, err
		}
		current.Name = updated.Name
		current.Pinned = updated.PinnedAt != nil
		if updated.PinnedAt != nil {
			current.PinnedAt = updated.PinnedAt.Format("2006-01-02T15:04:05Z07:00")
		} else {
			current.PinnedAt = ""
		}
		copy := current
		return &copy, nil
	}
	api, token := taskAPI(t, pg, runtime)
	call := func(method, path, body string, status int) string {
		t.Helper()
		w := visibilityRequest(api, token, method, path, body)
		require.Equal(t, status, w.Code, w.Body.String())
		return w.Body.String()
	}
	path := "/api/tasks/" + id
	var out dto.Task
	require.NoError(t, json.Unmarshal([]byte(call("PATCH", path, `{"name":"  renamed task  ","pinned":true}`, 200)), &out))
	require.Equal(t, "renamed task", out.Name)
	require.True(t, out.Pinned)
	require.NotEmpty(t, out.PinnedAt)
	persisted, err := store.GetTask(record.ID)
	require.NoError(t, err)
	require.Equal(t, "renamed task", persisted.Name)
	require.NotNil(t, persisted.PinnedAt)
	call("PATCH", path, `{"name":"`+strings.Repeat("任", 201)+`"}`, 400)
	call("PATCH", path, `{"name":"`+strings.Repeat("a", 16<<10)+`"}`, 413)
	call("PATCH", path, `{}`, 400)
	call("PATCH", path, `{"pinned":false}`, 200)
	out = dto.Task{}
	require.NoError(t, json.Unmarshal([]byte(call("GET", path, "", 200)), &out))
	require.False(t, out.Pinned)
	require.Empty(t, out.PinnedAt)
	require.Zero(t, out.LastActivity)
	call("GET", "/api/tasks/000"+id, "", 404)
	var list dto.TaskList
	require.NoError(t, json.Unmarshal([]byte(call("GET", "/api/tasks", "", 200)), &list))
	require.Len(t, list.Tasks, 1)
	require.Equal(t, id, list.Active)
	require.EqualValues(t, 123, list.Tasks[0].LastActivity)
	persisted, err = store.GetTask(record.ID)
	require.NoError(t, err)
	require.Nil(t, persisted.PinnedAt)
	require.Equal(t, "metadata fixture", persisted.Description)
}
