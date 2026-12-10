package settings

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestGetContract(t *testing.T) {
	m := mocks.NewMockSettings(t)
	h := &Handler{settings: m}
	m.On("Get", mock.Anything).Return(dto.Settings{Workers: 3, ConcurrencyLimit: 5, NotifyDigestMins: 30, BraveKeySet: true}, nil).Once()
	w := httptest.NewRecorder()
	h.Get(w, httptest.NewRequest("GET", "/api/settings", nil))
	require.Equal(t, 200, w.Code)
	require.Equal(t, "application/json", w.Header().Get("Content-Type"))
	require.JSONEq(t, `{
		"traffic_capture":false,"agent_traffic_binding":false,"llm_record":false,
		"web_search_enabled":false,"web_search_backend":"","brave_key_set":true,"tavily_key_set":false,
		"web_search_proxy":"","global_proxy":"","python_interpreter":"","workers":3,
		"task_concurrency_enabled":false,"task_concurrency_limit":5,"llm_pool_enabled":false,
		"llm_pool_bind_fallback":false,"constraints_inject_planner":false,"constraints_inject_worker":false,
		"noa_compaction":false,"notify_enabled":false,"notify_public_base_url":"","notify_digest_interval_min":30
	}`, w.Body.String())
}

func TestUpdateDecoding(t *testing.T) {
	for _, body := range []string{`{}`, `null`, `{"workers":null,"brave_search_api_key":null}`, `{} {}`} {
		m := mocks.NewMockSettings(t)
		h := &Handler{settings: m}
		m.On("Update", mock.Anything, dto.SettingsPatch{}).Return(dto.Settings{Workers: 3}, nil).Once()
		w := httptest.NewRecorder()
		h.Update(w, httptest.NewRequest("PUT", "/api/settings", strings.NewReader(body)))
		require.Equal(t, 200, w.Code, w.Body.String())
	}
	t.Run("explicit zero fields", func(t *testing.T) {
		m := mocks.NewMockSettings(t)
		h := &Handler{settings: m}
		input := dto.SettingsPatch{
			TrafficCapture: new(bool), AgentTrafficBinding: new(bool), LLMRecord: new(bool),
			WebSearchEnabled: new(bool), WebSearchBackend: new(string), BraveKey: new(string), TavilyKey: new(string),
			WebSearchProxy: new(string), GlobalProxy: new(string), PythonInterp: new(string), Workers: new(int),
			ConcurrencyEnabled: new(bool), ConcurrencyLimit: new(int), LLMPoolEnabled: new(bool), LLMPoolBindFallback: new(bool),
			ConstraintsInjectPlanner: new(bool), ConstraintsInjectWorker: new(bool), NoaCompaction: new(bool),
			NotifyEnabled: new(bool), NotifyBaseURL: new(string), NotifyDigestMins: new(int),
		}
		body, err := json.Marshal(input)
		require.NoError(t, err)
		m.On("Update", mock.Anything, input).Return(dto.Settings{}, nil).Once()
		w := httptest.NewRecorder()
		h.Update(w, httptest.NewRequest("PUT", "/api/settings", strings.NewReader(string(body))))
		require.Equal(t, 200, w.Code)
	})
}

func TestInvalidJSONAndErrorMapping(t *testing.T) {
	for _, body := range []string{"", "{", `{"workers":"3"}`, `[]`} {
		m := mocks.NewMockSettings(t)
		h := &Handler{settings: m}
		w := httptest.NewRecorder()
		h.Update(w, httptest.NewRequest("PUT", "/api/settings", strings.NewReader(body)))
		require.Equal(t, 400, w.Code)
		require.Contains(t, w.Body.String(), `"error":`)
		require.NotContains(t, w.Body.String(), "invalid JSON:")
	}
	for _, tc := range []struct {
		err    error
		status int
	}{
		{apperrors.New(apperrors.Invalid, "bad setting"), 400},
		{apperrors.New(apperrors.Unavailable, "database unavailable"), 503},
		{errors.New("storage failure"), 500},
	} {
		for _, method := range []string{"Get", "Update"} {
			m := mocks.NewMockSettings(t)
			h := &Handler{settings: m}
			w := httptest.NewRecorder()
			if method == "Get" {
				m.On("Get", mock.Anything).Return(dto.Settings{}, tc.err).Once()
				h.Get(w, httptest.NewRequest("GET", "/api/settings", nil))
			} else {
				m.On("Update", mock.Anything, dto.SettingsPatch{}).Return(dto.Settings{}, tc.err).Once()
				h.Update(w, httptest.NewRequest("PUT", "/api/settings", strings.NewReader(`{}`)))
			}
			require.Equal(t, tc.status, w.Code)
			require.Contains(t, w.Body.String(), tc.err.Error())
		}
	}
}

func TestWebSearchDecodingAndResults(t *testing.T) {
	for _, body := range []string{"", " \n", "{}", "null", "{} {}"} {
		m := mocks.NewMockSettings(t)
		m.On("TestWebSearch", mock.Anything, dto.WebSearchTestInput{}).
			Return(dto.WebSearchTestResult{OK: true, Count: 3, Backend: "ddgs"}).Once()
		w := httptest.NewRecorder()
		(&Handler{settings: m}).TestWebSearch(w, httptest.NewRequest("POST", "/api/settings/web-search/test", strings.NewReader(body)))
		require.Equal(t, 200, w.Code)
		require.JSONEq(t, `{"ok":true,"count":3,"backend":"ddgs"}`, w.Body.String())
	}
	m := mocks.NewMockSettings(t)
	in := dto.WebSearchTestInput{Backend: " brave-free ", Proxy: " http://proxy:80 ", BraveKey: "test-key", TavilyKey: "other-key"}
	m.On("TestWebSearch", mock.Anything, in).Return(dto.WebSearchTestResult{Error: "probe failed", Backend: in.Backend}).Once()
	w := httptest.NewRecorder()
	(&Handler{settings: m}).TestWebSearch(w, httptest.NewRequest("POST", "/api/settings/web-search/test", strings.NewReader(`{"web_search_backend":" brave-free ","web_search_proxy":" http://proxy:80 ","brave_search_api_key":"test-key","tavily_search_api_key":"other-key"}`)))
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"ok":false,"error":"probe failed","backend":" brave-free "}`, w.Body.String())
}

func TestWebSearchRejectsMalformedJSON(t *testing.T) {
	for _, body := range []string{"{", `[]`, `{"web_search_backend":3}`} {
		m := mocks.NewMockSettings(t)
		w := httptest.NewRecorder()
		(&Handler{settings: m}).TestWebSearch(w, httptest.NewRequest("POST", "/api/settings/web-search/test", strings.NewReader(body)))
		require.Equal(t, 400, w.Code)
		require.Contains(t, w.Body.String(), `"error":`)
	}
}
