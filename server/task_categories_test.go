package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	categoryhandler "github.com/Autumn-27/artex/api/handler/taskcategory"
	"github.com/Autumn-27/artex/common/dto"
	categorycomponent "github.com/Autumn-27/artex/component/taskcategory"
	taskcomponent "github.com/Autumn-27/artex/component/tasks"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

// TestTaskCategoryBatchRoute pins the contract of the batch move endpoint: it is
// registered ahead of the /api/tasks/{id}/... patterns, it validates the request
// before touching the database, and it reports unknown ids per task instead of
// failing the whole batch.
func TestTaskCategoryBatchRoute(t *testing.T) {
	s := newTestServer(t, t.TempDir(), "")

	h, token := newTestRouter(t, s)

	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/tasks/category/batch", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// category_id is required, and omitting it must not be read as "uncategorize".
	if rec := post(`{"task_ids":["1"]}`); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), "category_id is required") {
		t.Fatalf("missing category_id: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// An empty selection is rejected before any database work.
	if rec := post(`{"task_ids":[],"category_id":null}`); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), "task_ids 数量必须为") {
		t.Fatalf("empty task_ids: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Unknown and malformed ids come back as per-task failures on a 200, so the
	// caller can tell exactly which selections went stale.
	rec := post(`{"task_ids":["999999999","abc","999999999"],"category_id":null}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("batch status=%d body=%s", rec.Code, rec.Body.String())
	}
	var response struct {
		Items []struct {
			ID    string `json:"id"`
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		} `json:"items"`
		Category *struct {
			ID int64 `json:"id"`
		} `json:"category"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode: %v body=%s", err, rec.Body.String())
	}
	// The duplicate id is collapsed, so two entries remain.
	if len(response.Items) != 2 {
		t.Fatalf("items=%+v, want 2 after de-duplication", response.Items)
	}
	if response.Items[0].ID != "999999999" || response.Items[0].OK || response.Items[0].Error != "task not found" {
		t.Fatalf("unknown id entry=%+v", response.Items[0])
	}
	if response.Items[1].ID != "abc" || response.Items[1].OK || response.Items[1].Error != "bad task id" {
		t.Fatalf("malformed id entry=%+v", response.Items[1])
	}
	if response.Category != nil {
		t.Fatalf("category=%+v, want null when clearing", response.Category)
	}
}

func TestTaskCategoryRuntimeLifecycle(t *testing.T) {
	id := int64(3)
	task := taskWithLifecycleForTest(dto.TaskInfo{ID: "7"}, taskruntime.LifecycleSnapshot{CategoryID: &id, CategoryName: "before", Status: "done"})
	s := testServer(&Runtime{life: &Lifetime{}, registry: registryForTest("", task), ctx: t.Context(), engine: newEngine()})
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	t.Cleanup(s.shutdownForTest)
	for range 2 {
		_, err := categoryhandler.New(cfg)
		require.NoError(t, err)
	}
	runtime, err := taskruntime.Lookup(cfg)
	require.NoError(t, err)
	require.NoError(t, runtime.CommitCategoryChange(id, func() (*dto.TaskCategory, error) { return &dto.TaskCategory{ID: id, Name: "after"}, nil }))
	require.Equal(t, "after", task.SnapshotLifecycle().CategoryName)
	require.False(t, s.engine.Started("7"))
	s.shutdownForTest()
	_, err = taskruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}

func TestTaskCategoryAssignmentsSharePublishedRegistry(t *testing.T) {
	s := newTestServer(t, t.TempDir(), "")
	task, err := s.createTaskWithOptions("category publication", "", db.TaskCreateOptions{})
	require.NoError(t, err)
	s.ctx = t.Context()
	s.engine = s.buildEngine()
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	categories, err := categorycomponent.New(cfg)
	require.NoError(t, err)
	category, err := categories.Create(t.Context(), "shared category")
	require.NoError(t, err)
	tasks, err := taskcomponent.New(cfg)
	require.NoError(t, err)
	out, err := tasks.UpdateCategory(t.Context(), task.TaskID(), dto.TaskCategoryPatch{Present: true, CategoryID: &category.ID})
	require.NoError(t, err)
	require.Equal(t, category.Name, out.CategoryName)
	require.Equal(t, category.Name, task.SnapshotLifecycle().CategoryName)
	_, err = categories.Rename(t.Context(), category.ID, "renamed")
	require.NoError(t, err)
	require.Equal(t, "renamed", task.SnapshotLifecycle().CategoryName)
	// Another component must reuse the state published by both previous writes.
	another, err := taskcomponent.New(cfg)
	require.NoError(t, err)
	out, err = another.Get(t.Context(), task.TaskID())
	require.NoError(t, err)
	require.Equal(t, "renamed", out.CategoryName)
	batch, err := another.UpdateCategoryBatch(t.Context(), dto.TaskCategoryBatchInput{Present: true, TaskIDs: []string{task.TaskID()}})
	require.NoError(t, err)
	require.Equal(t, []dto.TaskCategoryBatchItem{{ID: task.TaskID(), OK: true}}, batch.Items)
	require.Nil(t, batch.Category)
	require.Nil(t, task.SnapshotLifecycle().CategoryID)
	require.Empty(t, task.SnapshotLifecycle().CategoryName)
	require.False(t, s.engine.Started(task.TaskID()), "classification must not start task execution")
}
