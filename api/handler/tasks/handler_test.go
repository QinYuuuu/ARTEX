package tasks

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestQueryProtocol(t *testing.T) {
	for _, tc := range []struct {
		name    string
		failure error
		status  int
	}{
		{"ok", nil, 200}, {"missing", apperrors.New(apperrors.NotFound, "task not found"), 404}, {"storage", errors.New("storage failed"), 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := mockcomponent.NewMockTasks(t)
			h := &Handler{tasks: c}
			c.EXPECT().Get(mock.Anything, "007").Return(&dto.Task{ID: "7", LLMProfileIDs: []int64{}, SourceTaskIDs: []string{}}, tc.failure).Once()
			r := httptest.NewRequest("GET", "/api/tasks/007", nil)
			r.SetPathValue("id", "007")
			w := httptest.NewRecorder()
			h.Get(w, r)
			require.Equal(t, tc.status, w.Code)
			require.Equal(t, "application/json", w.Header().Get("Content-Type"))
			if tc.failure != nil {
				require.JSONEq(t, `{"error":"`+tc.failure.Error()+`"}`, w.Body.String())
			} else {
				require.Contains(t, w.Body.String(), `"llm_profile_ids":[]`)
				require.Contains(t, w.Body.String(), `"source_task_ids":[]`)
				require.Contains(t, w.Body.String(), `"company_ids":null`)
			}
		})
	}
	c := mockcomponent.NewMockTasks(t)
	c.EXPECT().List(mock.Anything).Return(dto.TaskList{Tasks: []dto.Task{}}, nil).Once()
	w := httptest.NewRecorder()
	(&Handler{tasks: c}).List(w, httptest.NewRequest("GET", "/api/tasks", nil))
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"tasks":[],"active":""}`, w.Body.String())
}

func TestMetadataDecodeAndErrorPrecedence(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		missing    bool
		status     int
	}{
		{"invalid", `{`, false, 400}, {"wrong type", `{"name":7}`, false, 400},
		{"oversized", `{"name":"` + strings.Repeat("a", maxMetadataRequestSize) + `"}`, false, 413},
		{"missing before JSON", `{`, true, 404},
		{"missing before size", strings.Repeat(" ", maxMetadataRequestSize+1), true, 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := mockcomponent.NewMockTasks(t)
			var failure error
			if tc.missing {
				failure = apperrors.New(apperrors.NotFound, "task not found")
			}
			c.EXPECT().CheckExists(mock.Anything, "7").Return(failure).Once()
			r := httptest.NewRequest("PATCH", "/api/tasks/7", strings.NewReader(tc.body))
			r.SetPathValue("id", "7")
			w := httptest.NewRecorder()
			(&Handler{tasks: c}).UpdateMetadata(w, r)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.status == 413 {
				require.JSONEq(t, `{"error":"请求正文过大"}`, w.Body.String())
			}
		})
	}
}

func TestMetadataPreservesPartialFieldsAndSingleDecode(t *testing.T) {
	name := "  name  "
	pinned := false
	for _, tc := range []struct {
		body  string
		patch dto.TaskMetadataPatch
	}{
		{`{"pinned":false}`, dto.TaskMetadataPatch{Pinned: &pinned}},
		{`{"name":"  name  "} {"ignored":true}`, dto.TaskMetadataPatch{Name: &name}},
		{`{"name":null,"pinned":null,"unknown":1}`, dto.TaskMetadataPatch{}},
	} {
		c := mockcomponent.NewMockTasks(t)
		c.EXPECT().CheckExists(mock.Anything, "7").Return(nil).Once()
		c.EXPECT().UpdateMetadata(mock.Anything, "7", tc.patch).Return(&dto.Task{ID: "7"}, nil).Once()
		r := httptest.NewRequest(http.MethodPatch, "/api/tasks/7", strings.NewReader(tc.body))
		r.SetPathValue("id", "7")
		w := httptest.NewRecorder()
		(&Handler{tasks: c}).UpdateMetadata(w, r)
		require.Equal(t, 200, w.Code, w.Body.String())
	}
}

func TestMetadataWriteResponse(t *testing.T) {
	for _, tc := range []struct {
		name    string
		failure error
		status  int
	}{
		{"updated", nil, http.StatusOK},
		{"invalid", apperrors.New(apperrors.Invalid, "任务名称不能为空"), http.StatusBadRequest},
		{"removed during write", apperrors.New(apperrors.NotFound, "task not found"), http.StatusNotFound},
		{"storage failure", errors.New("write failed"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := mockcomponent.NewMockTasks(t)
			name := "  name  "
			pinned := true
			patch := dto.TaskMetadataPatch{Name: &name, Pinned: &pinned}
			c.EXPECT().CheckExists(mock.Anything, "7").Return(nil).Once()
			var out *dto.Task
			if tc.failure == nil {
				out = &dto.Task{ID: "7", Name: "name", Pinned: true, PinnedAt: "2026-12-10T00:00:00Z"}
			}
			c.EXPECT().UpdateMetadata(mock.Anything, "7", patch).Return(out, tc.failure).Once()
			r := httptest.NewRequest(http.MethodPatch, "/api/tasks/7", strings.NewReader(`{"name":"  name  ","pinned":true}`))
			r.SetPathValue("id", "7")
			w := httptest.NewRecorder()
			(&Handler{tasks: c}).UpdateMetadata(w, r)
			require.Equal(t, tc.status, w.Code)
			require.Equal(t, "application/json", w.Header().Get("Content-Type"))
			if tc.failure != nil {
				require.JSONEq(t, `{"error":"`+tc.failure.Error()+`"}`, w.Body.String())
				return
			}
			require.Contains(t, w.Body.String(), `"name":"name"`)
			require.Contains(t, w.Body.String(), `"pinned":true`)
			require.Contains(t, w.Body.String(), `"pinned_at":"2026-12-10T00:00:00Z"`)
		})
	}
}
