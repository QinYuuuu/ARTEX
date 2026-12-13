package agents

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

func request(fn http.HandlerFunc, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/", strings.NewReader(body))
	r.SetPathValue("key", "custom")
	r.SetPathValue("id", "42")
	w := httptest.NewRecorder()
	fn(w, r)
	return w
}

func TestPreparationPrecedesBodyDecoding(t *testing.T) {
	for _, tc := range []struct {
		name, action string
		status       int
		err          error
	}{
		{"missing", "", 404, apperrors.New(apperrors.NotFound, "agent not found")},
		{"builtin", "update", 400, apperrors.New(apperrors.Invalid, "内置 agent 不可修改名称/描述")},
		{"unavailable", "", 503, apperrors.New(apperrors.Unavailable, "offline")},
		{"database", "", 500, errors.New("query failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := mockcomponent.NewMockAgentConfigs(t)
			c.On("Prepare", mock.Anything, "custom", tc.action).Return(dto.AgentTarget{}, tc.err).Once()
			h := &Handler{agents: c}
			fn := h.SavePrompt
			if tc.action == "update" {
				fn = h.Update
			}
			w := request(fn, "{")
			require.Equal(t, tc.status, w.Code)
			require.Contains(t, w.Body.String(), tc.err.Error())
		})
	}
}

func TestConfigProfileThreeStatesAndBudgetEcho(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		present    bool
		id         *int64
	}{
		{name: "omitted", body: `{"max_turns":-2,"run_seconds":-3}`},
		{name: "clear", body: `{"max_turns":-2,"run_seconds":-3,"llm_profile_id":null}`, present: true},
		{name: "bind", body: `{"max_turns":-2,"run_seconds":-3,"llm_profile_id":8}`, present: true, id: new(int64(8))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := mockcomponent.NewMockAgentConfigs(t)
			a := dto.AgentTarget{ID: 7, Key: "custom"}
			c.On("Prepare", mock.Anything, "custom", "").Return(a, nil).Once()
			c.On("SaveConfig", mock.Anything, a, mock.MatchedBy(func(in dto.AgentConfigPatch) bool {
				require.Equal(t, tc.present, in.ProfilePresent)
				require.Equal(t, tc.id, in.LLMProfileID)
				require.Equal(t, -2, *in.MaxTurns)
				require.Equal(t, -3, *in.RunSeconds)
				return true
			})).Return(nil).Once()
			w := request((&Handler{agents: c}).SaveConfig, tc.body)
			require.Equal(t, 200, w.Code)
			require.JSONEq(t, `{"ok":true,"max_turns":-2,"run_seconds":-3}`, w.Body.String())
		})
	}
}

func TestConfigRejectsInvalidProfileEncoding(t *testing.T) {
	for _, body := range []string{`{"llm_profile_id":"8"}`, `{"llm_profile_id":1.5}`, `{"llm_profile_id":{}}`} {
		c := mockcomponent.NewMockAgentConfigs(t)
		c.On("Prepare", mock.Anything, "custom", "").Return(dto.AgentTarget{Key: "custom"}, nil).Once()
		w := request((&Handler{agents: c}).SaveConfig, body)
		require.Equal(t, 400, w.Code)
		require.JSONEq(t, `{"error":"llm_profile_id 格式错误"}`, w.Body.String())
	}
}

func TestPreviewRetainsLenientDecodeAndRenderErrorStatus(t *testing.T) {
	for _, body := range []string{"", "{", `{}`} {
		c := mockcomponent.NewMockAgentConfigs(t)
		a := dto.AgentTarget{Key: "custom"}
		c.On("Prepare", mock.Anything, "custom", "").Return(a, nil).Once()
		c.On("PreviewPrompt", mock.Anything, a, dto.AgentPreviewInput{}).Return(dto.AgentPreview{Error: "missing variable"}).Once()
		w := request((&Handler{agents: c}).PreviewPrompt, body)
		require.Equal(t, 200, w.Code)
		require.JSONEq(t, `{"rendered":"","error":"missing variable"}`, w.Body.String())
	}
}

func TestCreateAndTriggerProtocolErrors(t *testing.T) {
	t.Run("availability before JSON", func(t *testing.T) {
		c := mockcomponent.NewMockAgentConfigs(t)
		c.On("Ready", mock.Anything).Return(apperrors.New(apperrors.Unavailable, "offline")).Once()
		require.Equal(t, 503, request((&Handler{agents: c}).Create, "{").Code)
	})
	t.Run("duplicate", func(t *testing.T) {
		c := mockcomponent.NewMockAgentConfigs(t)
		c.On("Ready", mock.Anything).Return(nil).Once()
		c.On("Create", mock.Anything, dto.AgentCreate{Key: "custom", Name: "name"}).Return(dto.Agent{}, apperrors.New(apperrors.Conflict, "该 key 已存在")).Once()
		require.Equal(t, 409, request((&Handler{agents: c}).Create, `{"key":"custom","name":"name"}`).Code)
	})
	t.Run("bad trigger ID before JSON", func(t *testing.T) {
		c := mockcomponent.NewMockAgentConfigs(t)
		c.On("Ready", mock.Anything).Return(nil).Once()
		h := &Handler{agents: c}
		r := httptest.NewRequest("PATCH", "/", strings.NewReader("{"))
		r.SetPathValue("id", "bad")
		w := httptest.NewRecorder()
		h.UpdateTrigger(w, r)
		require.Equal(t, 400, w.Code)
		require.JSONEq(t, `{"error":"bad trigger id"}`, w.Body.String())
	})
}
