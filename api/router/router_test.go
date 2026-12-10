package router

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/Autumn-27/artex/internal/compat/legacyhttp"
)

// Stub every legacy endpoint so these tests exercise dispatch without creating
// a Server, connecting to PostgreSQL, or starting background workers.
func stubHandlers() legacyhttp.Handlers {
	var h legacyhttp.Handlers
	v := reflect.ValueOf(&h).Elem()
	for i := 0; i < v.NumField(); i++ {
		if v.Field(i).Type() != reflect.TypeFor[http.HandlerFunc]() {
			continue
		}
		name := v.Type().Field(i).Name
		v.Field(i).Set(reflect.ValueOf(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Handler", name)
			for _, key := range []string{"id", "iid", "binding_id", "requestID", "name", "file", "kind"} {
				w.Header().Set("X-Path-"+key, r.PathValue(key))
			}
			w.WriteHeader(http.StatusNoContent)
		})))
	}
	h.RequireAuth = func(next http.Handler) http.Handler { return next }
	h.WebUI = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Handler", "WebUI")
		w.WriteHeader(http.StatusOK)
	})
	return h
}

func TestRouteDispatch(t *testing.T) {
	h := newLegacy(stubHandlers(), stubSideHandler{})
	for _, tt := range []struct {
		method, path, handler string
		params                map[string]string
	}{
		{"GET", "/api/health", "Health", nil},
		{"HEAD", "/api/health", "Health", nil},
		{"POST", "/api/auth/login", "AuthLogin", nil},
		{"GET", "/api/update/check", "UpdateCheck", nil},
		{"GET", "/api/tasks", "ListTasks", nil},
		{"POST", "/api/tasks", "CreateTask", nil},
		{"PATCH", "/api/tasks/task-1", "UpdateTaskMetadata", map[string]string{"id": "task-1"}},
		{"POST", "/api/tasks/control/batch", "ControlTasksBatch", nil},
		{"POST", "/api/tasks/task-1/intents/42/control", "ControlIntent", map[string]string{"id": "task-1", "iid": "42"}},
		{"GET", "/api/exploration/findings/groups", "FindingGroups", nil},
		{"GET", "/api/exploration/findings/retests/active", "ListActiveFindingRetests", nil},
		{"GET", "/api/exploration/findings/7/traffic", "GetFindingTraffic", map[string]string{"id": "7"}},
		{"POST", "/api/exploration/findings/7/traffic", "BindFindingTraffic", map[string]string{"id": "7"}},
		{"PATCH", "/api/exploration/findings/7/traffic/9", "EditFindingTraffic", map[string]string{"id": "7", "binding_id": "9"}},
		{"DELETE", "/api/exploration/findings/7/traffic/9", "EditFindingTraffic", map[string]string{"id": "7", "binding_id": "9"}},
		{"PUT", "/api/exploration/findings/7/traffic/order", "EditFindingTraffic", map[string]string{"id": "7"}},
		{"GET", "/api/exploration/findings/7/traffic/9", "GetFindingTrafficDetail", map[string]string{"id": "7", "binding_id": "9"}},
		{"GET", "/api/exploration/findings/7/traffic/9/body", "GetFindingTrafficBody", map[string]string{"id": "7", "binding_id": "9"}},
		{"GET", "/api/skills/missing", "FsMissingSkills", nil},
		{"GET", "/api/skills/example/files/scripts/check.py", "FsReadFile", map[string]string{"name": "example", "file": "scripts/check.py"}},
		{"GET", "/api/visibility/skill/example", "PgSkillVisibility", map[string]string{"name": "example"}},
		{"GET", "/api/visibility/mcp/12", "PgResourceVisibility", map[string]string{"kind": "mcp", "id": "12"}},
	} {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(tt.method, tt.path, nil))
			if rec.Code != http.StatusNoContent || rec.Header().Get("X-Handler") != tt.handler {
				t.Fatalf("status=%d handler=%q, want 204 %q", rec.Code, rec.Header().Get("X-Handler"), tt.handler)
			}
			for key, want := range tt.params {
				if got := rec.Header().Get("X-Path-" + key); got != want {
					t.Errorf("path parameter %s=%q, want %q", key, got, want)
				}
			}
		})
	}
}

type stubSideHandler struct{}

func sideDispatch(w http.ResponseWriter, r *http.Request, name string) {
	w.Header().Set("X-Handler", name)
	for _, key := range []string{"id", "iid", "requestID"} {
		w.Header().Set("X-Path-"+key, r.PathValue(key))
	}
	w.WriteHeader(http.StatusNoContent)
}
func (stubSideHandler) Conversation(w http.ResponseWriter, r *http.Request) {
	sideDispatch(w, r, "conversation")
}
func (stubSideHandler) Main(w http.ResponseWriter, r *http.Request)   { sideDispatch(w, r, "main") }
func (stubSideHandler) Worker(w http.ResponseWriter, r *http.Request) { sideDispatch(w, r, "worker") }
func (stubSideHandler) Events(w http.ResponseWriter, r *http.Request) { sideDispatch(w, r, "events") }
func (stubSideHandler) Cancel(w http.ResponseWriter, r *http.Request) { sideDispatch(w, r, "cancel") }

func TestSideQuestionRoutes(t *testing.T) {
	h := newLegacy(stubHandlers(), stubSideHandler{})
	for _, tt := range []struct{ path, kind, id, iid string }{
		{"/api/conversations/1/side-questions", "conversation", "1", ""},
		{"/api/tasks/2/chat/side-questions", "main", "2", ""},
		{"/api/tasks/2/intents/42/side-questions", "worker", "2", "42"},
	} {
		for _, method := range []string{"GET", "POST", "DELETE"} {
			t.Run(method+" "+tt.path, func(t *testing.T) {
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, httptest.NewRequest(method, tt.path, nil))
				if rec.Code != 204 || rec.Header().Get("X-Handler") != tt.kind || rec.Header().Get("X-Path-id") != tt.id || rec.Header().Get("X-Path-iid") != tt.iid {
					t.Fatalf("status=%d headers=%v", rec.Code, rec.Header())
				}
			})
		}
	}
	for _, tt := range []struct{ method, path, kind string }{
		{"GET", "/api/side-questions/request-1/events", "events"},
		{"POST", "/api/side-questions/request-1/cancel", "cancel"},
	} {
		t.Run(tt.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(tt.method, tt.path, nil))
			if rec.Code != 204 || rec.Header().Get("X-Handler") != tt.kind || rec.Header().Get("X-Path-requestID") != "request-1" {
				t.Fatalf("status=%d headers=%v", rec.Code, rec.Header())
			}
		})
	}
}

func TestAPIBoundary(t *testing.T) {
	legacy := stubHandlers()
	authCalls := 0
	legacy.RequireAuth = func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authCalls++
			if r.Header.Get("Authorization") == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
	h := newLegacy(legacy, stubSideHandler{})
	for _, tt := range []struct {
		method, path string
		authorized   bool
		status, auth int
		cors         bool
	}{
		{"GET", "/api/tasks", false, 401, 1, true},
		{"OPTIONS", "/api/tasks", false, 204, 0, true},
		{"GET", "/api/tasks", true, 204, 1, true},
		{"GET", "/api/unknown", true, 404, 1, true},
		{"POST", "/api/tasks/task-1/intents/control/batch", true, 404, 1, true},
		{"PUT", "/api/health", true, 405, 1, true},
		{"GET", "/", false, 200, 0, false},
		{"GET", "/tasks/task-1", false, 200, 0, false},
		{"GET", "/_next/static/app.js", false, 200, 0, false},
		{"GET", "/api", false, 307, 0, false},
	} {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			authCalls = 0
			req := httptest.NewRequest(tt.method, tt.path, nil)
			if tt.authorized {
				req.Header.Set("Authorization", "test")
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tt.status || authCalls != tt.auth {
				t.Fatalf("status=%d authCalls=%d, want %d %d", rec.Code, authCalls, tt.status, tt.auth)
			}
			if got := rec.Header().Get("Access-Control-Allow-Origin") == "*"; got != tt.cors {
				t.Errorf("CORS=%v, want %v", got, tt.cors)
			}
			if tt.cors && (rec.Header().Get("Access-Control-Allow-Methods") != "GET,POST,PUT,DELETE,OPTIONS" || rec.Header().Get("Access-Control-Allow-Headers") != "Content-Type") {
				t.Errorf("CORS headers changed: %v", rec.Header())
			}
			if tt.status == 200 && rec.Header().Get("X-Handler") != "WebUI" {
				t.Error("frontend request did not reach WebUI")
			}
			if tt.status == 307 && rec.Header().Get("Location") != "/api/" {
				t.Errorf("unexpected redirect: %v", rec.Header())
			}
		})
	}
}
