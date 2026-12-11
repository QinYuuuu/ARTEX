package router

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	archivehandler "github.com/Autumn-27/artex/api/handler/taskarchive"
	categoryhandler "github.com/Autumn-27/artex/api/handler/taskcategory"
	taskhandler "github.com/Autumn-27/artex/api/handler/tasks"
	templatehandler "github.com/Autumn-27/artex/api/handler/tasktemplate"
	"github.com/Autumn-27/artex/api/middleware"
	authbuilder "github.com/Autumn-27/artex/builder/auth"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	archivecompat "github.com/Autumn-27/artex/internal/compat/taskarchive"
	categorycompat "github.com/Autumn-27/artex/internal/compat/taskcategory"
	taskscompat "github.com/Autumn-27/artex/internal/compat/tasks"
	"github.com/stretchr/testify/require"
)

func taskAPI(t *testing.T, pg *db.DB, runtime taskscompat.Bindings) (http.Handler, string) {
	t.Helper()
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := legacydb.Register(cfg, pg)
	require.NoError(t, err)
	t.Cleanup(release)
	release, err = taskscompat.Register(cfg, runtime)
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

func emptyTaskRuntime() taskscompat.Bindings {
	return taskscompat.Bindings{
		ActiveIDFunc:          func() string { return "" },
		SetActiveFunc:         func(string) bool { return false },
		TaskQueuedFunc:        func(string) (bool, bool) { return false, false },
		RunTaskFunc:           func(string) { panic("unexpected run") },
		ResolveReportTaskFunc: func(string) (dto.TaskReportSource, bool) { return dto.TaskReportSource{}, false },
		ResolveAuditTaskFunc:  func(string) (taskscompat.AuditTask, bool) { return nil, false },
		ListFunc:              func() []dto.Task { return nil },
		GetFunc:               func(string) *dto.Task { return nil },
		LastActivityFunc:      func(string) int64 { return 0 },
		UpdateMetadataFunc:    func(string, dto.TaskMetadataPatch) (*dto.Task, error) { panic("unexpected write") },
		ValidateProfilesFunc:  func([]int64) error { return nil },
		TaskExistsFunc:        func(string) bool { return false },
		CreateTaskFunc:        func(context.Context, dto.TaskCreate) (dto.Task, error) { panic("unexpected write") },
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
		{"POST", "/api/active", `{"id":"7"}`, 404}, {"POST", "/api/active", "{", 400},
		{"GET", "/api/report", "", 404}, {"GET", "/api/report?task=active", "", 404},
		{"GET", "/api/report?task=missing", "", 404},
		{"GET", "/api/audit", "", 200}, {"GET", "/api/audit?task=active", "", 200},
		{"GET", "/api/audit?task=missing", "", 200},
	} {
		require.Equal(t, 401, visibilityRequest(api, "", tc.method, tc.path, tc.body).Code)
		w := visibilityRequest(api, token, tc.method, tc.path, tc.body)
		require.Equal(t, tc.status, w.Code, w.Body.String())
		require.Equal(t, "application/json", w.Header().Get("Content-Type"))
		require.Equal(t, 405, visibilityRequest(api, token, "TRACE", tc.path, "").Code)
	}
	require.JSONEq(t, `{"tasks":[],"active":""}`, visibilityRequest(api, token, "GET", "/api/tasks", "").Body.String())
}

func TestActiveTaskRoute(t *testing.T) {
	runtime := emptyTaskRuntime()
	active := "previous"
	runtime.ActiveIDFunc = func() string { return active }
	runtime.SetActiveFunc = func(id string) bool {
		if id != "7" {
			return false
		}
		active = id
		return true
	}
	runtime.TaskQueuedFunc = func(id string) (bool, bool) {
		require.Equal(t, "7", id)
		return true, true
	}
	api, token := taskAPI(t, nil, runtime)
	require.Equal(t, 401, visibilityRequest(api, "", "POST", "/api/active", `{"id":"7"}`).Code)
	require.Equal(t, "previous", active)
	w := visibilityRequest(api, token, "POST", "/api/active", `{"id":"7"}`)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.JSONEq(t, `{"active":"7"}`, w.Body.String())
	require.JSONEq(t, `{"tasks":[],"active":"7"}`, visibilityRequest(api, token, "GET", "/api/tasks", "").Body.String())
}

type auditRouteTask struct{ snapshot dto.TaskAudit }

func (t auditRouteTask) Audit() []dto.TaskAuditEntry  { return t.snapshot.Entries }
func (t auditRouteTask) Attributions() map[string]int { return t.snapshot.Attributions }

func TestTaskAuditRoute(t *testing.T) {
	runtime := emptyTaskRuntime()
	runtime.ResolveAuditTaskFunc = func(id string) (taskscompat.AuditTask, bool) {
		switch id {
		case "", "active", "7":
			return auditRouteTask{snapshot: dto.TaskAudit{
				Entries:      []dto.TaskAuditEntry{{TS: 1700000000, Tool: "Read", Action: "allow"}},
				Attributions: map[string]int{"ok": 1},
			}}, true
		case "8":
			return auditRouteTask{snapshot: dto.TaskAudit{Entries: []dto.TaskAuditEntry{}, Attributions: map[string]int{}}}, true
		default:
			return nil, false
		}
	}
	api, token := taskAPI(t, nil, runtime)
	for _, tc := range []struct{ query, body string }{
		{"", `{"entries":[{"ts":1700000000,"tool":"Read","action":"allow"}],"attributions":{"ok":1}}`},
		{"?task=active", `{"entries":[{"ts":1700000000,"tool":"Read","action":"allow"}],"attributions":{"ok":1}}`},
		{"?task=7", `{"entries":[{"ts":1700000000,"tool":"Read","action":"allow"}],"attributions":{"ok":1}}`},
		{"?task=8", `{"entries":[],"attributions":{}}`},
		{"?task=missing", `[]`},
		{"?task=%207%20", `[]`},
	} {
		path := "/api/audit" + tc.query
		require.Equal(t, 401, visibilityRequest(api, "", "GET", path, "").Code)
		w := visibilityRequest(api, token, "GET", path, "")
		require.Equal(t, 200, w.Code, w.Body.String())
		require.Equal(t, "application/json", w.Header().Get("Content-Type"))
		require.JSONEq(t, tc.body, w.Body.String())
		require.Equal(t, 405, visibilityRequest(api, token, "POST", path, "").Code)
	}
}

func TestTaskReportRoutePostgres(t *testing.T) {
	pg := tests.InitTestDB(t)
	tasks := db.NewTaskStoreWithDB(pg)
	first, err := tasks.CreateTaskWithOptions("report first", "first goal", db.TaskCreateOptions{})
	require.NoError(t, err)
	second, err := tasks.CreateTaskWithOptions("report second", "second goal", db.TaskCreateOptions{})
	require.NoError(t, err)
	firstStore := db.NewExplorationStoreWithDB(pg, first.ExplorationID)
	_, err = firstStore.AddNode(db.KindFinding, map[string]any{"name": "first finding", "severity": "high"}, 0, "confirmed", "human", nil)
	require.NoError(t, err)
	_, err = firstStore.AddNode(db.KindFact, map[string]any{"name": "excluded fact"}, 0, "confirmed", "human", nil)
	require.NoError(t, err)
	_, err = db.NewExplorationStoreWithDB(pg, second.ExplorationID).AddNode(db.KindFinding, map[string]any{"name": "second finding", "severity": "low"}, 0, "confirmed", "human", nil)
	require.NoError(t, err)
	_, err = db.NewAssetStoreWithDB(pg).UpsertRootDomain(db.UpsertRootDomainReq{Domain: "report.example", TaskID: second.ID})
	require.NoError(t, err)
	firstID, secondID := strconv.FormatInt(first.ID, 10), strconv.FormatInt(second.ID, 10)
	runtime := emptyTaskRuntime()
	runtime.ResolveReportTaskFunc = func(id string) (dto.TaskReportSource, bool) {
		var task *db.Task
		switch id {
		case "", "active", firstID:
			task = first
		case secondID:
			task = second
		default:
			return dto.TaskReportSource{}, false
		}
		return dto.TaskReportSource{Description: task.Description, Goal: task.Goal, ExplorationID: task.ExplorationID}, true
	}
	api, token := taskAPI(t, pg, runtime)
	for _, query := range []string{"", "?task=active", "?task=" + firstID, "?task=" + secondID} {
		w := visibilityRequest(api, token, "GET", "/api/report"+query, "")
		require.Equal(t, 200, w.Code, w.Body.String())
		require.Equal(t, "text/markdown; charset=utf-8", w.Header().Get("Content-Type"))
		require.Contains(t, w.Body.String(), "确认发现：**1** 个")
		require.Contains(t, w.Body.String(), "root_domain 1", "asset counts retain their global scope")
		require.NotContains(t, w.Body.String(), "excluded fact")
		if query == "?task="+secondID {
			require.Contains(t, w.Body.String(), "report second")
			require.Contains(t, w.Body.String(), "second finding")
			require.NotContains(t, w.Body.String(), "first finding")
		} else {
			require.Contains(t, w.Body.String(), "report first")
			require.Contains(t, w.Body.String(), "first finding")
			require.NotContains(t, w.Body.String(), "second finding")
		}
	}
	w := visibilityRequest(api, token, "GET", "/api/report?task=missing", "")
	require.Equal(t, 404, w.Code)
	require.JSONEq(t, `{"error":"no active task"}`, w.Body.String())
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

func categoryAPI(t *testing.T, pg *db.DB) (http.Handler, string) {
	t.Helper()
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := legacydb.Register(cfg, pg)
	require.NoError(t, err)
	t.Cleanup(release)
	release, err = categorycompat.Register(cfg, categorycompat.Bindings{CommitChangeFunc: func(_ int64, commit func() (*dto.TaskCategory, error)) error { _, err := commit(); return err }})
	require.NoError(t, err)
	t.Cleanup(release)
	h, err := categoryhandler.New(cfg)
	require.NoError(t, err)
	mux := http.NewServeMux()
	registerTaskCategoryRoutes(mux, h)
	key := []byte("task-category-test-key")
	token, err := authbuilder.Sign(key)
	require.NoError(t, err)
	return middleware.CORS(middleware.RequireAuth(key, mux)), token
}

func TestTaskCategoryManagementWithoutDatabase(t *testing.T) {
	api, token := categoryAPI(t, nil)
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/api/task-categories", "", 500},
		{"POST", "/api/task-categories", `{"name":"x"}`, 500},
		{"POST", "/api/task-categories", `{}`, 400},
		{"PATCH", "/api/task-categories/7", `{"name":"x"}`, 500},
		{"PATCH", "/api/task-categories/abc", `{`, 400},
		{"DELETE", "/api/task-categories/7", "", 500},
	} {
		require.Equal(t, 401, visibilityRequest(api, "", tc.method, tc.path, tc.body).Code)
		w := visibilityRequest(api, token, tc.method, tc.path, tc.body)
		require.Equal(t, tc.status, w.Code, w.Body.String())
		require.Equal(t, "application/json", w.Header().Get("Content-Type"))
		require.Equal(t, 405, visibilityRequest(api, token, "TRACE", tc.path, "").Code)
	}
}

func TestTaskCategoryManagementPostgres(t *testing.T) {
	pg := tests.InitTestDB(t)
	api, token := categoryAPI(t, pg)
	base := "/api/task-categories"
	w := visibilityRequest(api, token, "GET", base, "")
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"categories":[]}`, w.Body.String())
	w = visibilityRequest(api, token, "POST", base, `{"name":"  Alpha\t分类  "}`)
	require.Equal(t, 201, w.Code, w.Body.String())
	var category dto.TaskCategory
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &category))
	require.Equal(t, "Alpha 分类", category.Name)
	require.False(t, category.CreatedAt.IsZero())
	require.NotContains(t, w.Body.String(), "nkey")
	require.Equal(t, 409, visibilityRequest(api, token, "POST", base, `{"name":"alpha 分类"}`).Code)
	other := visibilityRequest(api, token, "POST", base, `{"name":"Beta"}`)
	require.Equal(t, 201, other.Code)
	store := db.NewTaskStoreWithDB(pg)
	task, err := store.CreateTaskWithOptions("category contract", "", db.TaskCreateOptions{CategoryID: &category.ID})
	require.NoError(t, err)
	path := fmt.Sprintf("%s/%d", base, category.ID)
	w = visibilityRequest(api, token, "PATCH", path, `{"name":" BETA "}`)
	require.Equal(t, 409, w.Code, w.Body.String())
	w = visibilityRequest(api, token, "PATCH", path, `{"name":" Renamed "}`)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &category))
	require.Equal(t, "Renamed", category.Name)
	require.Equal(t, 1, category.TaskCount)
	w = visibilityRequest(api, token, "GET", base, "")
	var listed struct {
		Categories []dto.TaskCategory `json:"categories"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &listed))
	require.Len(t, listed.Categories, 2)
	require.Equal(t, "Beta", listed.Categories[0].Name)
	require.Equal(t, "Renamed", listed.Categories[1].Name)
	require.Equal(t, 1, listed.Categories[1].TaskCount)
	w = visibilityRequest(api, token, "DELETE", path, "")
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, fmt.Sprintf(`{"deleted":%d}`, category.ID), w.Body.String())
	loaded, err := store.GetTask(task.ID)
	require.NoError(t, err)
	require.Nil(t, loaded.CategoryID)
	require.Empty(t, loaded.CategoryName)
	require.Equal(t, 404, visibilityRequest(api, token, "DELETE", path, "").Code)
	require.Equal(t, 404, visibilityRequest(api, token, "PATCH", path, `{"name":"gone"}`).Code)
	for _, id := range []string{"0", "-1"} {
		require.Equal(t, 404, visibilityRequest(api, token, "DELETE", base+"/"+id, "").Code)
	}
}

func templateAPI(t *testing.T, pg *db.DB) (http.Handler, string) {
	t.Helper()
	cfg := &config.Config{RuntimeID: t.Name()}
	_, err := templatehandler.New(cfg)
	require.Error(t, err)
	release, err := legacydb.Register(cfg, pg)
	require.NoError(t, err)
	t.Cleanup(release)
	// Construction borrows the same initialized pool and creates no runtime.
	for range 2 {
		_, err = templatehandler.New(cfg)
		require.NoError(t, err)
	}
	h, err := templatehandler.New(cfg)
	require.NoError(t, err)
	mux := http.NewServeMux()
	registerTaskTemplateRoutes(mux, h)
	key := []byte("task-template-test-key")
	token, err := authbuilder.Sign(key)
	require.NoError(t, err)
	return middleware.CORS(middleware.RequireAuth(key, mux)), token
}

func TestTaskTemplateRoutesUnavailable(t *testing.T) {
	api, token := templateAPI(t, nil)
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/task-templates"}, {"POST", "/api/task-templates"},
		{"PATCH", "/api/task-templates/invalid"}, {"DELETE", "/api/task-templates/invalid"},
	} {
		require.Equal(t, 401, visibilityRequest(api, "", tc.method, tc.path, `{`).Code)
		w := visibilityRequest(api, token, tc.method, tc.path, `{`)
		require.Equal(t, 503, w.Code)
		require.JSONEq(t, `{"error":"管理后台数据源(PostgreSQL)未连接"}`, w.Body.String())
		require.Equal(t, 405, visibilityRequest(api, token, "TRACE", tc.path, "").Code)
	}
}

func TestTaskTemplateRoutesPostgres(t *testing.T) {
	pg := tests.InitTestDB(t)
	api, token := templateAPI(t, pg)
	base := "/api/task-templates"
	do := func(method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := visibilityRequest(api, token, method, path, body)
		require.Equal(t, status, w.Code, w.Body.String())
		return w
	}
	require.JSONEq(t, `{"templates":[]}`, do("GET", base, "", 200).Body.String())
	category, err := db.NewTaskCategoryStoreWithDB(pg).Create(t.Context(), "template category")
	require.NoError(t, err)
	w := do("POST", base, fmt.Sprintf(`{"name":"  Sample\tTemplate  ","description":" description ","goal":" goal ","category_id":%d,"intercept_rules":[{"enabled":true,"kind":"exact_ip","pattern":" 192.0.2.1 ","note":" note "}]}`, category.ID), 201)
	var created dto.TaskTemplate
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.Equal(t, "Sample Template", created.Name)
	require.Equal(t, "description", created.Description)
	require.Equal(t, "goal", created.Goal)
	require.Equal(t, &category.ID, created.CategoryID)
	require.Equal(t, "block", created.InterceptRules[0].Action)
	require.Equal(t, "192.0.2.1", created.InterceptRules[0].Pattern)
	require.Equal(t, " note ", created.InterceptRules[0].Note)
	require.False(t, created.CreatedAt.IsZero())
	require.False(t, created.UpdatedAt.IsZero())
	require.NotContains(t, w.Body.String(), "nkey")
	path := fmt.Sprintf("%s/%d", base, created.ID)
	do("POST", base, `{"name":"sample template","description":"d","goal":"g"}`, 409)
	second := do("POST", base, `{"name":"Second","description":"d","goal":"g"}`, 201)
	var other dto.TaskTemplate
	require.NoError(t, json.Unmarshal(second.Body.Bytes(), &other))
	do("PATCH", path, `{"name":"SECOND"}`, 409)
	var updated dto.TaskTemplate
	w = do("PATCH", path, `{"goal":" patched goal "}`, 200)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &updated))
	require.Equal(t, "patched goal", updated.Goal)
	require.Equal(t, created.Description, updated.Description)
	require.Equal(t, created.CategoryID, updated.CategoryID)
	require.Equal(t, created.InterceptRules, updated.InterceptRules)
	do("PATCH", path, `{"goal":null}`, 400)
	do("PATCH", path, `{}`, 400)
	do("PATCH", path, `{"goal":"`+strings.Repeat("界", 16001)+`"}`, 400)
	do("POST", base, `{"name":"oversized","description":"`+strings.Repeat("x", 512<<10)+`","goal":"g"}`, 413)
	do("PATCH", path, `{"intercept_rules":[{"kind":"exact_ip","pattern":"bad"}]}`, 400)
	do("PATCH", path, `{} {}`, 400)
	do("PATCH", path, `{"category_id":null,"intercept_rules":null}`, 200)
	var cleared dto.TaskTemplate
	w = do("PATCH", path, `{"description":"new description","name":null}`, 200)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &cleared))
	require.Equal(t, created.Name, cleared.Name)
	require.Nil(t, cleared.CategoryID)
	require.NotNil(t, cleared.InterceptRules)
	require.Empty(t, cleared.InterceptRules)
	var listed struct {
		Templates []dto.TaskTemplate `json:"templates"`
	}
	require.NoError(t, json.Unmarshal(do("GET", base, "", 200).Body.Bytes(), &listed))
	require.Len(t, listed.Templates, 2)
	require.Equal(t, created.ID, listed.Templates[0].ID)
	require.Equal(t, other.ID, listed.Templates[1].ID)
	require.JSONEq(t, fmt.Sprintf(`{"deleted":%d}`, created.ID), do("DELETE", path, "", 200).Body.String())
	do("DELETE", path, "", 404)
	do("PATCH", path, `{"goal":"gone"}`, 404)
	do("DELETE", base+"/0", "", 404)
	do("PATCH", base+"/-1", `{"goal":"g"}`, 404)
	// Store writes remain bound to the initialized pool, even after repeated construction.
	require.NoError(t, pg.Ping())
}

func TestTaskTemplateConcurrentPatchesPostgres(t *testing.T) {
	pg := tests.InitTestDB(t)
	api, token := templateAPI(t, pg)
	w := visibilityRequest(api, token, "POST", "/api/task-templates", `{"name":"concurrent","description":"initial","goal":"initial"}`)
	require.Equal(t, 201, w.Code, w.Body.String())
	var row dto.TaskTemplate
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &row))
	path := fmt.Sprintf("/api/task-templates/%d", row.ID)
	start := make(chan struct{})
	responses := make(chan *httptest.ResponseRecorder, 2)
	var wg sync.WaitGroup
	for _, body := range []string{`{"description":"description patch"}`, `{"goal":"goal patch"}`} {
		wg.Go(func() { <-start; responses <- visibilityRequest(api, token, "PATCH", path, body) })
	}
	close(start)
	wg.Wait()
	close(responses)
	for response := range responses {
		require.Equal(t, 200, response.Code, response.Body.String())
	}
	stored, err := db.NewTaskTemplateStoreWithDB(pg).GetTaskTemplate(row.ID)
	require.NoError(t, err)
	require.Equal(t, "description patch", stored.Description)
	require.Equal(t, "goal patch", stored.Goal)
}

func taskArchiveAPI(t *testing.T, pg *db.DB, wakes *int) (http.Handler, string) {
	t.Helper()
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := legacydb.Register(cfg, pg)
	require.NoError(t, err)
	t.Cleanup(release)
	release, err = archivecompat.Register(cfg, archivecompat.Bindings{TaskSourcesFunc: func(string) []int64 { return nil }, NotifyWorkerFunc: func() { *wakes++ }})
	require.NoError(t, err)
	t.Cleanup(release)
	h, err := archivehandler.New(cfg)
	require.NoError(t, err)
	mux := http.NewServeMux()
	registerTaskArchiveRoutes(mux, h)
	key := []byte("task-archive-test-key")
	token, err := authbuilder.Sign(key)
	require.NoError(t, err)
	return middleware.CORS(middleware.RequireAuth(key, mux)), token
}

func TestTaskArchiveRoutesWithoutDatabase(t *testing.T) {
	wakes := 0
	api, token := taskArchiveAPI(t, nil, &wakes)
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/api/task-archives", "", 500},
		{"GET", "/api/task-archives/1", "", 500},
		{"POST", "/api/tasks/1/archive", "", 500},
		{"POST", "/api/tasks/archive/batch", `{"task_ids":[]}`, 400},
		{"POST", "/api/task-archives/1/restore", "", 500},
		{"POST", "/api/task-archives/restore/batch", `{"archive_ids":[]}`, 400},
		{"DELETE", "/api/task-archives/1", "", 500},
		{"POST", "/api/task-archives/delete/batch", `{"archive_ids":[]}`, 400},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			w := visibilityRequest(api, "", tc.method, tc.path, tc.body)
			require.Equal(t, 401, w.Code)
			w = visibilityRequest(api, token, tc.method, tc.path, tc.body)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			require.Equal(t, "application/json", w.Header().Get("Content-Type"))
			w = visibilityRequest(api, token, "TRACE", tc.path, "")
			require.Equal(t, 405, w.Code)
		})
	}
	require.Zero(t, wakes)
}

func TestTaskArchiveRoutesPostgres(t *testing.T) {
	pg := tests.InitTestDB(t)
	wakes := 0
	api, token := taskArchiveAPI(t, pg, &wakes)
	call := func(method, path, body string, status int) string {
		t.Helper()
		w := visibilityRequest(api, token, method, path, body)
		require.Equal(t, status, w.Code, w.Body.String())
		return w.Body.String()
	}
	require.JSONEq(t, `{"items":null,"total":0,"page":1,"size":20}`, call("GET", "/api/task-archives", "", 200))
	require.JSONEq(t, `{"error":"归档不存在"}`, call("GET", "/api/task-archives/0", "", 404))
	tasks := db.NewTaskStoreWithDB(pg)
	task, err := tasks.CreateTaskWithOptions("archive api", "verify 202", db.TaskCreateOptions{})
	require.NoError(t, err)
	path := fmt.Sprintf("/api/tasks/%d/archive", task.ID)
	call("POST", path, "{}", 409)
	require.Zero(t, wakes)
	require.NoError(t, tasks.SetPaused(task.ID, true))
	var queued dto.TaskArchive
	require.NoError(t, json.Unmarshal([]byte(call("POST", path, "{}", 202)), &queued))
	require.Positive(t, queued.ID)
	require.Equal(t, db.ArchiveQueued, queued.State)
	require.Equal(t, 1, wakes)
	archivePath := fmt.Sprintf("/api/task-archives/%d", queued.ID)
	call("GET", archivePath, "", 200)
	var page dto.TaskArchivePage
	require.NoError(t, json.Unmarshal([]byte(call("GET", fmt.Sprintf("/api/task-archives?page=1&size=10&q=%d", task.ID), "", 200)), &page))
	require.Len(t, page.Items, 1)
	require.Equal(t, task.ID, page.Items[0].TaskID)
	// Only the worker can make a queued archive ready. Set that persisted
	// fixture state explicitly; HTTP construction must never start a worker.
	ready := func() {
		_, err := pg.Exec(`UPDATE task_archives SET state='ready' WHERE id=$1`, queued.ID)
		require.NoError(t, err)
	}
	call("POST", archivePath+"/restore", "", 409)
	for _, tc := range []struct{ method, path, body, state string }{
		{"POST", archivePath + "/restore", "", db.RestoreQueued},
		{"DELETE", archivePath, "", db.DeleteQueued},
		{"POST", "/api/task-archives/restore/batch", fmt.Sprintf(`{"archive_ids":[%d,%d]}`, queued.ID, queued.ID), db.RestoreQueued},
		{"POST", "/api/task-archives/delete/batch", fmt.Sprintf(`{"archive_ids":[%d]}`, queued.ID), db.DeleteQueued},
	} {
		ready()
		call(tc.method, tc.path, tc.body, 202)
		var current dto.TaskArchive
		require.NoError(t, json.Unmarshal([]byte(call("GET", archivePath, "", 200)), &current))
		require.Equal(t, tc.state, current.State)
	}
	var batch dto.TaskArchiveBatch
	require.NoError(t, json.Unmarshal([]byte(call("POST", "/api/tasks/archive/batch", fmt.Sprintf(`{"task_ids":["%d","bad"]}`, task.ID), 202)), &batch))
	require.Len(t, batch.Items, 2)
	require.False(t, batch.Items[0].OK)
	require.Equal(t, "bad", batch.Items[0].ID)
	require.Equal(t, 6, wakes)
}

func TestTaskChatRoutes(t *testing.T) {
	mux := http.NewServeMux()
	registerTaskChatRoutes(mux, chatRouteStub{})
	for _, tt := range []struct{ method, path, action, task, query string }{
		{"GET", "/api/tasks/007/chat/status", "status", "007", ""},
		{"POST", "/api/tasks/7/chat/stop", "stop", "7", ""},
	} {
		t.Run(tt.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(tt.method, tt.path, nil))
			require.Equal(t, 204, w.Code)
			require.Equal(t, tt.action, w.Header().Get("X-Action"))
			require.Equal(t, tt.task, w.Header().Get("X-Task"))
			require.Equal(t, tt.query, w.Header().Get("X-Query"))
		})
	}
}
