package tasks

import (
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

func TestCreateProtocol(t *testing.T) {
	c := mockcomponent.NewMockTasks(t)
	h := &Handler{tasks: c}
	w := httptest.NewRecorder()
	h.Create(w, httptest.NewRequest("POST", "/api/tasks", strings.NewReader("{")))
	require.Equal(t, 400, w.Code)
	require.Contains(t, w.Body.String(), "bad json")

	c.EXPECT().Create(mock.Anything, dto.TaskCreate{Description: "d", Goal: "g"}).Return(nil, apperrors.New(apperrors.Invalid, "bad profile")).Once()
	w = httptest.NewRecorder()
	h.Create(w, httptest.NewRequest("POST", "/api/tasks", strings.NewReader(`{"description":"d","goal":"g"}`)))
	require.Equal(t, 400, w.Code)
	require.JSONEq(t, `{"error":"bad profile"}`, w.Body.String())

	c.EXPECT().Create(mock.Anything, dto.TaskCreate{Description: "d", Goal: "g"}).Return(&dto.Task{ID: "7"}, nil).Once()
	w = httptest.NewRecorder()
	h.Create(w, httptest.NewRequest("POST", "/api/tasks", strings.NewReader(`{"description":"d","goal":"g"}`)))
	require.Equal(t, 201, w.Code)
	require.Contains(t, w.Body.String(), `"id":"7"`)
}

func TestDeleteProtocol(t *testing.T) {
	c := mockcomponent.NewMockTasks(t)
	h := &Handler{tasks: c}
	c.EXPECT().PrepareDelete(mock.Anything, "x").Return("", apperrors.New(apperrors.Invalid, "任务 id 无效")).Once()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodDelete, "/api/tasks/x", nil)
	r.SetPathValue("id", "x")
	h.Delete(w, r)
	require.Equal(t, 400, w.Code)
	require.JSONEq(t, `{"error":"任务 id 无效"}`, w.Body.String())

	c.EXPECT().PrepareDelete(mock.Anything, "7").Return("7", nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodDelete, "/api/tasks/7", strings.NewReader("{"))
	r.SetPathValue("id", "7")
	h.Delete(w, r)
	require.Equal(t, 400, w.Code)
	require.Contains(t, w.Body.String(), "invalid JSON")

	c.EXPECT().PrepareDelete(mock.Anything, "7").Return("7", nil).Once()
	c.EXPECT().Delete(mock.Anything, "7", dto.TaskDeleteOptions{}).Return(dto.TaskDeleteResult{}, apperrors.New(apperrors.Conflict, "任务正在删除")).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodDelete, "/api/tasks/7", nil)
	r.SetPathValue("id", "7")
	h.Delete(w, r)
	require.Equal(t, 409, w.Code)

	c.EXPECT().PrepareDelete(mock.Anything, "7").Return("7", nil).Once()
	c.EXPECT().Delete(mock.Anything, "7", dto.TaskDeleteOptions{DeleteFiles: true}).Return(dto.TaskDeleteResult{Deleted: "7", CleanupWarning: "cleanup incomplete"}, nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodDelete, "/api/tasks/7", strings.NewReader(`{"delete_files":true}`))
	r.SetPathValue("id", "7")
	h.Delete(w, r)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"deleted":"7","assets_deleted":0,"assets_detached":0,"traffic_deleted":0,"files_deleted":false,"findings_deleted":0,"llm_records_deleted":0,"cleanup_warning":"cleanup incomplete"}`, w.Body.String())
}

func TestUpdateCategoryProtocol(t *testing.T) {
	c := mockcomponent.NewMockTasks(t)
	h := &Handler{tasks: c}
	c.EXPECT().CheckExists(mock.Anything, "7").Return(apperrors.New(apperrors.NotFound, "task not found")).Once()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPatch, "/api/tasks/7/category", strings.NewReader("{"))
	r.SetPathValue("id", "7")
	h.UpdateCategory(w, r)
	require.Equal(t, 404, w.Code)

	c.EXPECT().CheckExists(mock.Anything, "7").Return(nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPatch, "/api/tasks/7/category", strings.NewReader("{}"))
	r.SetPathValue("id", "7")
	h.UpdateCategory(w, r)
	require.Equal(t, 400, w.Code)
	require.JSONEq(t, `{"error":"category_id is required"}`, w.Body.String())

	c.EXPECT().CheckExists(mock.Anything, "7").Return(nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPatch, "/api/tasks/7/category", strings.NewReader(`{"category_id":0}`))
	r.SetPathValue("id", "7")
	h.UpdateCategory(w, r)
	require.Equal(t, 400, w.Code)
	require.JSONEq(t, `{"error":"任务分类 id 无效"}`, w.Body.String())

	c.EXPECT().CheckExists(mock.Anything, "7").Return(nil).Once()
	c.EXPECT().UpdateCategory(mock.Anything, "7", dto.TaskCategoryPatch{Present: true}).Return(&dto.Task{ID: "7"}, nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPatch, "/api/tasks/7/category", strings.NewReader(`{"category_id":null}`))
	r.SetPathValue("id", "7")
	h.UpdateCategory(w, r)
	require.Equal(t, 200, w.Code)

	categoryID := int64(3)
	c.EXPECT().CheckExists(mock.Anything, "7").Return(nil).Once()
	c.EXPECT().UpdateCategory(mock.Anything, "7", dto.TaskCategoryPatch{Present: true, CategoryID: &categoryID}).Return(nil, apperrors.New(apperrors.Conflict, "分类名称已存在")).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPatch, "/api/tasks/7/category", strings.NewReader(`{"category_id":3}`))
	r.SetPathValue("id", "7")
	h.UpdateCategory(w, r)
	require.Equal(t, 409, w.Code)
}

func TestUpdateCategoryBatchProtocol(t *testing.T) {
	c := mockcomponent.NewMockTasks(t)
	h := &Handler{tasks: c}
	w := httptest.NewRecorder()
	h.UpdateCategoryBatch(w, httptest.NewRequest(http.MethodPost, "/api/tasks/category/batch", strings.NewReader(`{"task_ids":[],"category_id":`+strings.Repeat(" ", maxCategoryRequestSize)+`}`)))
	require.Equal(t, 413, w.Code)
	require.JSONEq(t, `{"error":"请求正文过大"}`, w.Body.String())

	categoryID := int64(3)
	c.EXPECT().UpdateCategoryBatch(mock.Anything, dto.TaskCategoryBatchInput{TaskIDs: []string{"7"}, CategoryID: &categoryID, Present: true}).Return(dto.TaskCategoryBatchResult{
		Items:    []dto.TaskCategoryBatchItem{{ID: "7", OK: true}},
		Category: &dto.TaskCategory{ID: 3, Name: "c"},
	}, nil).Once()
	w = httptest.NewRecorder()
	h.UpdateCategoryBatch(w, httptest.NewRequest(http.MethodPost, "/api/tasks/category/batch", strings.NewReader(`{"task_ids":["7"],"category_id":3}`)))
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"items":[{"id":"7","ok":true}]`)
	require.Contains(t, w.Body.String(), `"category":{"id":3`)
}

func TestRespondMapsUnavailable(t *testing.T) {
	c := mockcomponent.NewMockTasks(t)
	h := &Handler{tasks: c}
	c.EXPECT().List(mock.Anything).Return(dto.TaskList{}, apperrors.New(apperrors.Unavailable, "db down")).Once()
	w := httptest.NewRecorder()
	h.List(w, httptest.NewRequest("GET", "/api/tasks", nil))
	require.Equal(t, 503, w.Code)
	require.JSONEq(t, `{"error":"db down"}`, w.Body.String())
}
