package tasks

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

func TestUpdateLLMProtocol(t *testing.T) {
	c := mockcomponent.NewMockTasks(t)
	h := &Handler{tasks: c}
	c.EXPECT().CheckExists(mock.Anything, "7").Return(apperrors.New(apperrors.NotFound, "task not found")).Once()
	w := httptest.NewRecorder()
	r := httptest.NewRequest("PUT", "/api/tasks/7/llm", strings.NewReader("{"))
	r.SetPathValue("id", "7")
	h.UpdateLLM(w, r)
	require.Equal(t, 404, w.Code)

	c.EXPECT().CheckExists(mock.Anything, "7").Return(nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest("PUT", "/api/tasks/7/llm", strings.NewReader("{"))
	r.SetPathValue("id", "7")
	h.UpdateLLM(w, r)
	require.Equal(t, 400, w.Code)
	require.Contains(t, w.Body.String(), "bad json")

	active := int64(3)
	c.EXPECT().CheckExists(mock.Anything, "7").Return(nil).Once()
	c.EXPECT().UpdateLLM(mock.Anything, "7", dto.TaskLLMPatch{LLMProfileIDs: []int64{3}, ActiveLLMProfileID: &active}).
		Return(dto.TaskLLMUpdateResult{ID: "7", LLMProfileIDs: []int64{3}, ReopenedIntents: 1}, nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest("PUT", "/api/tasks/7/llm", strings.NewReader(`{"llm_profile_ids":[3],"active_llm_profile_id":3}`))
	r.SetPathValue("id", "7")
	h.UpdateLLM(w, r)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"id":"7","llm_profile_ids":[3],"active_llm_profile_id":null,"llm_failover_state":"","reopened_intents":1}`, w.Body.String())

	c.EXPECT().LLMResolution(mock.Anything, "7").Return(dto.TaskLLMRoles{
		MainAgent: dto.TaskLLMResolution{Source: "global_profile", Available: true},
	}, nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest("GET", "/api/tasks/7/llm/resolution", nil)
	r.SetPathValue("id", "7")
	h.LLMResolution(w, r)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"mainagent":{"name":"","format":"","model":"","source":"global_profile","available":true},"planner":{"name":"","format":"","model":"","source":"","available":false},"worker":{"name":"","format":"","model":"","source":"","available":false}}`, w.Body.String())
}
