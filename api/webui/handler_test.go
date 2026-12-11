package webui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStaticFilesAndSPAFallback(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"index.html":           "<html>home</html>",
		"tasks/index.html":     "<html>tasks</html>",
		"settings.html":        "<html>settings</html>",
		"_next/static/app.css": "body { color: red; }",
	} {
		file := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0755))
		require.NoError(t, os.WriteFile(file, []byte(content), 0644))
	}
	h := newHandler(os.DirFS(dir))
	for _, tc := range []struct{ path, body, contentType string }{
		{"/", "<html>home</html>", "text/html"},
		{"/tasks", "<html>tasks</html>", "text/html"},
		{"/tasks/", "<html>tasks</html>", "text/html"},
		{"/settings", "<html>settings</html>", "text/html"},
		{"/unknown/route", "<html>home</html>", "text/html"},
		{"/_next/static/app.css", "body { color: red; }", "text/css"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Equal(t, tc.body, w.Body.String())
			require.Contains(t, w.Header().Get("Content-Type"), tc.contentType)
		})
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodHead, "/_next/static/app.css", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Empty(t, w.Body.String())
}
