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

func TestGoalProtocol(t *testing.T) {
	c := mockcomponent.NewMockTasks(t)
	h := &Handler{tasks: c}
	c.EXPECT().AddGoal(mock.Anything, "7", dto.GoalInput{Text: "g"}).Return(dto.Goal{}, apperrors.New(apperrors.Conflict, "任务正在删除,无法新增目标")).Once()
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/api/tasks/7/goals", strings.NewReader(`{"text":"g"}`))
	r.SetPathValue("id", "7")
	h.AddGoal(w, r)
	require.Equal(t, 409, w.Code)
	require.JSONEq(t, `{"error":"任务正在删除,无法新增目标"}`, w.Body.String())

	w = httptest.NewRecorder()
	r = httptest.NewRequest("POST", "/api/tasks/7/goals", strings.NewReader("{"))
	r.SetPathValue("id", "7")
	h.AddGoal(w, r)
	require.Equal(t, 400, w.Code)
	require.JSONEq(t, `{"error":"invalid JSON"}`, w.Body.String())

	c.EXPECT().AddGoal(mock.Anything, "7", dto.GoalInput{Text: "g"}).Return(dto.Goal{ID: "1", Text: "g", Origin: "human"}, nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest("POST", "/api/tasks/7/goals", strings.NewReader(`{"text":"g"}`))
	r.SetPathValue("id", "7")
	h.AddGoal(w, r)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"id":"1"`)

	w = httptest.NewRecorder()
	r = httptest.NewRequest("PATCH", "/api/tasks/7/goals/x", strings.NewReader("{"))
	r.SetPathValue("id", "7")
	r.SetPathValue("gid", "x")
	h.EditGoal(w, r)
	require.Equal(t, 400, w.Code)
	require.JSONEq(t, `{"error":"bad goal id"}`, w.Body.String())

	c.EXPECT().ListGoals(mock.Anything, "7").Return([]dto.Goal{}, nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest("GET", "/api/tasks/7/goals", nil)
	r.SetPathValue("id", "7")
	h.ListGoals(w, r)
	require.JSONEq(t, `{"goals":[]}`, w.Body.String())

	c.EXPECT().DeleteGoal(mock.Anything, "7", int64(3)).Return(nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest("DELETE", "/api/tasks/7/goals/3", nil)
	r.SetPathValue("id", "7")
	r.SetPathValue("gid", "3")
	h.DeleteGoal(w, r)
	require.JSONEq(t, `{"ok":true}`, w.Body.String())
}

func TestConstraintProtocol(t *testing.T) {
	c := mockcomponent.NewMockTasks(t)
	h := &Handler{tasks: c}
	c.EXPECT().AddConstraint(mock.Anything, "7", dto.ConstraintInput{Text: "c", Kind: "maybe"}).Return(dto.Constraint{}, apperrors.New(apperrors.Invalid, "kind 必须是 allow 或 deny")).Once()
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/api/tasks/7/constraints", strings.NewReader(`{"text":"c","kind":"maybe"}`))
	r.SetPathValue("id", "7")
	h.AddConstraint(w, r)
	require.Equal(t, 400, w.Code)
	require.JSONEq(t, `{"error":"kind 必须是 allow 或 deny"}`, w.Body.String())

	w = httptest.NewRecorder()
	r = httptest.NewRequest("PATCH", "/api/tasks/7/constraints/x", strings.NewReader("{"))
	r.SetPathValue("id", "7")
	r.SetPathValue("cid", "x")
	h.EditConstraint(w, r)
	require.Equal(t, 400, w.Code)
	require.JSONEq(t, `{"error":"bad constraint id"}`, w.Body.String())

	c.EXPECT().ListConstraints(mock.Anything, "7").Return([]dto.Constraint{}, nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest("GET", "/api/tasks/7/constraints", nil)
	r.SetPathValue("id", "7")
	h.ListConstraints(w, r)
	require.JSONEq(t, `{"constraints":[]}`, w.Body.String())

	c.EXPECT().DeleteConstraint(mock.Anything, "7", int64(4)).Return(nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest("DELETE", "/api/tasks/7/constraints/4", nil)
	r.SetPathValue("id", "7")
	r.SetPathValue("cid", "4")
	h.DeleteConstraint(w, r)
	require.JSONEq(t, `{"ok":true}`, w.Body.String())
}

func TestEditConstraintDecodesBeforeCallingComponent(t *testing.T) {
	for _, tc := range []struct {
		name   string
		body   string
		status int
	}{
		{"invalid input", "{", http.StatusBadRequest},
		{"accepted", `{"kind":"deny","text":"private"}`, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := mockcomponent.NewMockTasks(t)
			h := &Handler{tasks: c}
			w := httptest.NewRecorder()
			body := strings.NewReader(tc.body)
			r := httptest.NewRequest(http.MethodPatch, "/api/tasks/7/constraints/4", body)
			r.SetPathValue("id", "7")
			r.SetPathValue("cid", "4")
			if tc.status == http.StatusOK {
				c.EXPECT().EditConstraint(mock.Anything, "7", int64(4), dto.ConstraintInput{Kind: "deny", Text: "private"}).
					Return(dto.Constraint{ID: "4", Kind: "deny", Text: "private"}, nil).Once()
			}
			h.EditConstraint(w, r)
			require.Equal(t, tc.status, w.Code)
		})
	}
}
