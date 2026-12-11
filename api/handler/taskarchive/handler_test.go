package taskarchive

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/require"
)

func TestArchiveHandlerRequestsAndResponses(t *testing.T) {
	for _, tc := range []struct {
		name, method, path, id, body string
		arg                          any
		result                       any
		status                       int
		want                         string
	}{
		{"List", "GET", "/api/task-archives?q=hello&state=archived&page=bad&size=10", "", "", dto.TaskArchiveQuery{Search: "hello", State: "archived", Size: 10}, dto.TaskArchivePage{Page: 1, Size: 10}, 200, `{"items":null,"page":1,"size":10,"total":0}`},
		{"Get", "GET", "/api/task-archives/0", "0", "", int64(0), (*dto.TaskArchive)(nil), 200, `null`},
		{"Queue", "POST", "/api/tasks/+001/archive", "+001", "", "+001", (*dto.TaskArchive)(nil), 202, `null`},
		{"Restore", "POST", "/api/task-archives/-1/restore", "-1", "", int64(-1), (*dto.TaskArchive)(nil), 202, `null`},
		{"Delete", "DELETE", "/api/task-archives/11", "11", "", int64(11), (*dto.TaskArchive)(nil), 202, `null`},
		{"QueueBatch", "POST", "/api/tasks/archive/batch", "", `{"task_ids":["01","bad"]}`, []string{"01", "bad"}, dto.TaskArchiveBatch{Items: []dto.TaskArchiveBatchItem{{ID: "bad", Error: "任务 id 无效"}}}, 202, `{"items":[{"id":"bad","ok":false,"queued":false,"error":"任务 id 无效"}]}`},
		{"RestoreBatch", "POST", "/api/task-archives/restore/batch", "", `{"archive_ids":[11,12]} {"ignored":true}`, []int64{11, 12}, dto.TaskArchiveBatch{Items: []dto.TaskArchiveBatchItem{}}, 202, `{"items":[]}`},
		{"DeleteBatch", "POST", "/api/task-archives/delete/batch", "", `{"archive_ids":[11,11]}`, []int64{11, 11}, dto.TaskArchiveBatch{Items: []dto.TaskArchiveBatchItem{{ID: "11", Archive: 11, OK: true, Queued: true}}}, 202, `{"items":[{"id":"11","archive_id":11,"ok":true,"queued":true}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archives := mockcomponent.NewMockTaskArchives(t)
			h := &Handler{archives: archives}
			r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)).WithContext(t.Context())
			r.SetPathValue("id", tc.id)
			archives.On(tc.name, r.Context(), tc.arg).Return(tc.result, nil).Once()
			w := httptest.NewRecorder()
			archiveMethods(h)[tc.name](w, r)
			require.Equal(t, tc.status, w.Code)
			require.JSONEq(t, tc.want, w.Body.String())
			require.Equal(t, "application/json", w.Header().Get("Content-Type"))
		})
	}
}

func archiveMethods(h *Handler) map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{"List": h.List, "Get": h.Get, "Queue": h.Queue, "Restore": h.Restore, "Delete": h.Delete, "QueueBatch": h.QueueBatch, "RestoreBatch": h.RestoreBatch, "DeleteBatch": h.DeleteBatch}
}

func TestArchiveHandlerRejectsMalformedProtocol(t *testing.T) {
	for _, method := range []string{"Get", "Restore", "Delete", "QueueBatch", "RestoreBatch", "DeleteBatch"} {
		t.Run(method, func(t *testing.T) {
			h := &Handler{archives: mockcomponent.NewMockTaskArchives(t)}
			r := httptest.NewRequest("POST", "/", strings.NewReader("{"))
			r.SetPathValue("id", "not-a-number")
			w := httptest.NewRecorder()
			archiveMethods(h)[method](w, r)
			require.Equal(t, 400, w.Code)
			if strings.HasSuffix(method, "Batch") {
				require.JSONEq(t, `{"error":"unexpected EOF"}`, w.Body.String())
			} else {
				require.JSONEq(t, `{"error":"归档 id 无效"}`, w.Body.String())
			}
		})
	}
}

func TestArchiveHandlerErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{
		{apperrors.New(apperrors.Invalid, "bad batch"), 400},
		{apperrors.New(apperrors.NotFound, "missing"), 404},
		{apperrors.New(apperrors.Conflict, "queued"), 409},
		{errors.New("storage failed"), 500},
	} {
		t.Run(tc.err.Error(), func(t *testing.T) {
			archives := mockcomponent.NewMockTaskArchives(t)
			h := &Handler{archives: archives}
			r := httptest.NewRequest("POST", "/api/task-archives/11/restore", nil)
			r.SetPathValue("id", "11")
			archives.EXPECT().Restore(r.Context(), int64(11)).Return(nil, tc.err).Once()
			w := httptest.NewRecorder()
			h.Restore(w, r)
			require.Equal(t, tc.status, w.Code)
			require.Contains(t, w.Body.String(), tc.err.Error())
		})
	}
}
