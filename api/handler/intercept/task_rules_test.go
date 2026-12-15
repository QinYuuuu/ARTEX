package intercept

import (
	"net/http/httptest"
	"strings"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestTaskRulesProtocol(t *testing.T) {
	c := mockcomponent.NewMockAssetIntercept(t)
	c.EXPECT().Ready(mock.Anything).Return(nil).Maybe()
	h := &Handler{assets: c}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/tasks/x/intercept-rules", nil)
	r.SetPathValue("id", "x")
	h.TaskListRules(w, r)
	require.Equal(t, 400, w.Code)
	require.JSONEq(t, `{"error":"bad task id"}`, w.Body.String())

	c.EXPECT().ListTaskRules(mock.Anything, int64(7)).Return([]dto.AssetInterceptRule{}, nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest("GET", "/api/tasks/7/intercept-rules", nil)
	r.SetPathValue("id", "7")
	h.TaskListRules(w, r)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"rules":[]}`, w.Body.String())

	c.EXPECT().CreateTaskRule(mock.Anything, int64(7), dto.TaskAssetInterceptRuleInput{Kind: "exact_domain", Pattern: "x"}).
		Return(dto.AssetInterceptRule{ID: 1, Action: "block"}, nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest("POST", "/api/tasks/7/intercept-rules", strings.NewReader(`{"kind":"exact_domain","pattern":"x"}`))
	r.SetPathValue("id", "7")
	h.TaskCreateRule(w, r)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"id":1`)

	c.EXPECT().CreateTaskRule(mock.Anything, int64(7), mock.Anything).Return(dto.AssetInterceptRule{}, apperrors.New(apperrors.Invalid, "kind invalid")).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest("POST", "/api/tasks/7/intercept-rules", strings.NewReader(`{"kind":"bad"}`))
	r.SetPathValue("id", "7")
	h.TaskCreateRule(w, r)
	require.Equal(t, 400, w.Code)
	require.JSONEq(t, `{"error":"kind invalid"}`, w.Body.String())

	c.EXPECT().UpdateTaskRule(mock.Anything, int64(7), int64(1), dto.TaskAssetInterceptRuleInput{
		Action: "allow", Kind: "exact_domain", Pattern: "example.test",
	}).Return(dto.AssetInterceptRule{ID: 1, Action: "allow"}, nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest("PUT", "/api/tasks/7/intercept-rules/1", strings.NewReader(`{"action":"allow","kind":"exact_domain","pattern":"example.test"}`))
	r.SetPathValue("id", "7")
	r.SetPathValue("rid", "1")
	h.TaskUpdateRule(w, r)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"action":"allow"`)

	c.EXPECT().DeleteTaskRule(mock.Anything, int64(7), int64(1)).Return(true, nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest("DELETE", "/api/tasks/7/intercept-rules/1", nil)
	r.SetPathValue("id", "7")
	r.SetPathValue("rid", "1")
	h.TaskDeleteRule(w, r)
	require.JSONEq(t, `{"deleted":true}`, w.Body.String())

	c.EXPECT().ToggleTaskRule(mock.Anything, int64(7), int64(1), true).Return(nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest("POST", "/api/tasks/7/intercept-rules/1/toggle", strings.NewReader(`{"enabled":true}`))
	r.SetPathValue("id", "7")
	r.SetPathValue("rid", "1")
	h.TaskToggleRule(w, r)
	require.JSONEq(t, `{"ok":true,"enabled":true}`, w.Body.String())
}
