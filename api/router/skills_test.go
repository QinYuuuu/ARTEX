package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

type skillRouteStub struct{}

func skillRouteResponse(w http.ResponseWriter, r *http.Request, action string) {
	w.Header().Set("X-Action", action)
	w.Header().Set("X-Name", r.PathValue("name"))
	w.Header().Set("X-File", r.PathValue("file"))
	w.WriteHeader(204)
}
func (skillRouteStub) GitStatus(w http.ResponseWriter, r *http.Request) {
	skillRouteResponse(w, r, "GitStatus")
}
func (skillRouteStub) GitSync(w http.ResponseWriter, r *http.Request) {
	skillRouteResponse(w, r, "GitSync")
}
func (skillRouteStub) List(w http.ResponseWriter, r *http.Request) { skillRouteResponse(w, r, "List") }
func (skillRouteStub) Create(w http.ResponseWriter, r *http.Request) {
	skillRouteResponse(w, r, "Create")
}
func (skillRouteStub) Upload(w http.ResponseWriter, r *http.Request) {
	skillRouteResponse(w, r, "Upload")
}
func (skillRouteStub) Delete(w http.ResponseWriter, r *http.Request) {
	skillRouteResponse(w, r, "Delete")
}
func (skillRouteStub) Missing(w http.ResponseWriter, r *http.Request) {
	skillRouteResponse(w, r, "Missing")
}
func (skillRouteStub) Usage(w http.ResponseWriter, r *http.Request) {
	skillRouteResponse(w, r, "Usage")
}
func (skillRouteStub) UpdateMeta(w http.ResponseWriter, r *http.Request) {
	skillRouteResponse(w, r, "UpdateMeta")
}
func (skillRouteStub) CreateDir(w http.ResponseWriter, r *http.Request) {
	skillRouteResponse(w, r, "CreateDir")
}
func (skillRouteStub) ListFiles(w http.ResponseWriter, r *http.Request) {
	skillRouteResponse(w, r, "ListFiles")
}
func (skillRouteStub) ReadFile(w http.ResponseWriter, r *http.Request) {
	skillRouteResponse(w, r, "ReadFile")
}
func (skillRouteStub) WriteFile(w http.ResponseWriter, r *http.Request) {
	skillRouteResponse(w, r, "WriteFile")
}
func (skillRouteStub) DeletePath(w http.ResponseWriter, r *http.Request) {
	skillRouteResponse(w, r, "DeletePath")
}
func TestSkillRoutes(t *testing.T) {
	mux := http.NewServeMux()
	registerSkillRoutes(mux, skillRouteStub{})
	for _, tc := range []struct{ method, path, action, name, file string }{
		{"GET", "/api/skills/git-source", "GitStatus", "", ""},
		{"POST", "/api/skills/git-source/sync", "GitSync", "", ""},
		{"GET", "/api/skills", "List", "", ""},
		{"POST", "/api/skills", "Create", "", ""},
		{"POST", "/api/skills/upload", "Upload", "", ""},
		{"DELETE", "/api/skills/demo", "Delete", "demo", ""},
		{"GET", "/api/skills/missing", "Missing", "", ""},
		{"GET", "/api/skills/demo/usage", "Usage", "demo", ""},
		{"PUT", "/api/skills/demo/meta", "UpdateMeta", "demo", ""},
		{"POST", "/api/skills/demo/dirs", "CreateDir", "demo", ""},
		{"GET", "/api/skills/demo/files", "ListFiles", "demo", ""},
		{"GET", "/api/skills/demo/files/docs/readme.md", "ReadFile", "demo", "docs/readme.md"},
		{"PUT", "/api/skills/demo/files/docs/readme.md", "WriteFile", "demo", "docs/readme.md"},
		{"DELETE", "/api/skills/demo/files/docs/readme.md", "DeletePath", "demo", "docs/readme.md"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
			require.Equal(t, 204, w.Code)
			require.Equal(t, tc.action, w.Header().Get("X-Action"))
			require.Equal(t, tc.name, w.Header().Get("X-Name"))
			require.Equal(t, tc.file, w.Header().Get("X-File"))
		})
	}
}
