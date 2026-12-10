package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

type llmRouteStub struct{}

func (llmRouteStub) Status(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Action", "Status")
	w.Header().Set("X-ID", r.PathValue("id"))
	w.WriteHeader(204)
}
func (llmRouteStub) Configure(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Action", "Configure")
	w.Header().Set("X-ID", r.PathValue("id"))
	w.WriteHeader(204)
}
func (llmRouteStub) Test(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Action", "Test")
	w.Header().Set("X-ID", r.PathValue("id"))
	w.WriteHeader(204)
}
func (llmRouteStub) Records(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Action", "Records")
	w.Header().Set("X-ID", r.PathValue("id"))
	w.WriteHeader(204)
}
func (llmRouteStub) DeleteRecords(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Action", "DeleteRecords")
	w.Header().Set("X-ID", r.PathValue("id"))
	w.WriteHeader(204)
}
func (llmRouteStub) RecordTasks(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Action", "RecordTasks")
	w.Header().Set("X-ID", r.PathValue("id"))
	w.WriteHeader(204)
}
func (llmRouteStub) TokenByModel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Action", "TokenByModel")
	w.Header().Set("X-ID", r.PathValue("id"))
	w.WriteHeader(204)
}
func (llmRouteStub) Record(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Action", "Record")
	w.Header().Set("X-ID", r.PathValue("id"))
	w.WriteHeader(204)
}
func (llmRouteStub) Profiles(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Action", "Profiles")
	w.Header().Set("X-ID", r.PathValue("id"))
	w.WriteHeader(204)
}
func (llmRouteStub) SaveProfile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Action", "SaveProfile")
	w.Header().Set("X-ID", r.PathValue("id"))
	w.WriteHeader(204)
}
func (llmRouteStub) DeleteProfile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Action", "DeleteProfile")
	w.Header().Set("X-ID", r.PathValue("id"))
	w.WriteHeader(204)
}
func (llmRouteStub) ActivateProfile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Action", "ActivateProfile")
	w.Header().Set("X-ID", r.PathValue("id"))
	w.WriteHeader(204)
}
func (llmRouteStub) RetryPolicy(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Action", "RetryPolicy")
	w.Header().Set("X-ID", r.PathValue("id"))
	w.WriteHeader(204)
}
func (llmRouteStub) SaveRetryPolicy(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Action", "SaveRetryPolicy")
	w.Header().Set("X-ID", r.PathValue("id"))
	w.WriteHeader(204)
}
func (llmRouteStub) Pool(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Action", "Pool")
	w.Header().Set("X-ID", r.PathValue("id"))
	w.WriteHeader(204)
}
func (llmRouteStub) ResetPool(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Action", "ResetPool")
	w.Header().Set("X-ID", r.PathValue("id"))
	w.WriteHeader(204)
}
func (llmRouteStub) Models(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Action", "Models")
	w.Header().Set("X-ID", r.PathValue("id"))
	w.WriteHeader(204)
}

func TestLLMRoutes(t *testing.T) {
	mux := http.NewServeMux()
	registerLLMRoutes(mux, llmRouteStub{})
	for _, tc := range []struct{ method, path, action, id string }{
		{"GET", "/api/llm", "Status", ""},
		{"POST", "/api/llm", "Configure", ""},
		{"POST", "/api/llm/test", "Test", ""},
		{"GET", "/api/llm/records", "Records", ""},
		{"DELETE", "/api/llm/records", "DeleteRecords", ""},
		{"GET", "/api/llm/records/tasks", "RecordTasks", ""},
		{"GET", "/api/llm/records/by-model", "TokenByModel", ""},
		{"GET", "/api/llm/records/42", "Record", "42"},
		{"GET", "/api/llm/profiles", "Profiles", ""},
		{"POST", "/api/llm/profiles", "SaveProfile", ""},
		{"DELETE", "/api/llm/profiles/42", "DeleteProfile", "42"},
		{"POST", "/api/llm/profiles/active", "ActivateProfile", ""},
		{"GET", "/api/llm/retry-policy", "RetryPolicy", ""},
		{"POST", "/api/llm/retry-policy", "SaveRetryPolicy", ""},
		{"GET", "/api/llm/pool", "Pool", ""},
		{"POST", "/api/llm/pool/reset", "ResetPool", ""},
		{"POST", "/api/llm/models", "Models", ""},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
			require.Equal(t, 204, w.Code)
			require.Equal(t, tc.action, w.Header().Get("X-Action"))
			require.Equal(t, tc.id, w.Header().Get("X-ID"))
		})
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("PATCH", "/api/llm/profiles", nil))
	require.Equal(t, 405, w.Code)
}
