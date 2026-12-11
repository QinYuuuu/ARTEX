package router

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	archivehandler "github.com/Autumn-27/artex/api/handler/taskarchive"
	"github.com/Autumn-27/artex/api/middleware"
	authbuilder "github.com/Autumn-27/artex/builder/auth"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	legacy "github.com/Autumn-27/artex/internal/compat/taskarchive"
	"github.com/stretchr/testify/require"
)

func taskArchiveAPI(t *testing.T, pg *db.DB, wakes *int) (http.Handler, string) {
	t.Helper()
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := legacydb.Register(cfg, pg)
	require.NoError(t, err)
	t.Cleanup(release)
	release, err = legacy.Register(cfg, legacy.Bindings{TaskSourcesFunc: func(string) []int64 { return nil }, NotifyWorkerFunc: func() { *wakes++ }})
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
