package router

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	workspacehandler "github.com/Autumn-27/artex/api/handler/workspace"
	"github.com/Autumn-27/artex/api/middleware"
	authbuilder "github.com/Autumn-27/artex/builder/auth"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func workspaceAPI(t *testing.T) (http.Handler, string, string) {
	t.Helper()
	root := t.TempDir()
	mux := http.NewServeMux()
	registerWorkspaceRoutes(mux, workspacehandler.New(root))
	key := []byte("workspace-test-signing-key")
	token, err := authbuilder.Sign(key)
	require.NoError(t, err)
	return middleware.CORS(middleware.RequireAuth(key, mux)), root, token
}

func workspaceRequest(api http.Handler, token, method, path string, body io.Reader) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/workspace/"+path, body)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	api.ServeHTTP(w, r)
	return w
}

func TestWorkspaceRoutesRequireAuthAndMethods(t *testing.T) {
	api, _, token := workspaceAPI(t)
	for _, tc := range []struct{ method, path string }{
		{"GET", "list"}, {"GET", "read"}, {"POST", "write"}, {"POST", "mkdir"},
		{"DELETE", "delete"}, {"GET", "download"}, {"POST", "upload"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			api.ServeHTTP(w, httptest.NewRequest(tc.method, "/api/workspace/"+tc.path, nil))
			require.Equal(t, 401, w.Code)
			w = workspaceRequest(api, token, "PATCH", tc.path, nil)
			require.Equal(t, 405, w.Code)
		})
	}
}

func TestWorkspaceHTTPFileLifecycle(t *testing.T) {
	api, root, token := workspaceAPI(t)
	w := workspaceRequest(api, token, "GET", "list", nil)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"path":"","entries":[]}`, w.Body.String())
	w = workspaceRequest(api, token, "POST", "mkdir", strings.NewReader(`{"path":"docs"}`))
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"ok":true,"path":"docs"}`, w.Body.String())
	w = workspaceRequest(api, token, "POST", "write", strings.NewReader(`{"path":"docs/note.txt","content":"hello"}`))
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"ok":true,"path":"docs/note.txt"}`, w.Body.String())
	w = workspaceRequest(api, token, "GET", "read?path=docs/note.txt", nil)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"path":"docs/note.txt","size":5,"binary":false,"content":"hello"}`, w.Body.String())
	w = workspaceRequest(api, token, "GET", "list?path=docs", nil)
	require.Equal(t, 200, w.Code)
	var list dto.WorkspaceList
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	info, err := os.Stat(filepath.Join(root, "docs", "note.txt"))
	require.NoError(t, err)
	require.Equal(t, dto.WorkspaceList{Path: "docs", Entries: []dto.WorkspaceEntry{{Name: "note.txt", Path: "docs/note.txt", Size: 5, MTime: info.ModTime().UnixMilli()}}}, list)
	w = workspaceRequest(api, token, "GET", "download?path=docs/note.txt", nil)
	require.Equal(t, 200, w.Code)
	require.Equal(t, "hello", w.Body.String())
	require.Equal(t, `attachment; filename="note.txt"; filename*=UTF-8''note.txt`, w.Header().Get("Content-Disposition"))
	w = workspaceRequest(api, token, "DELETE", "delete?path=docs", nil)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"ok":true}`, w.Body.String())
	w = workspaceRequest(api, token, "GET", "read?path=docs/note.txt", nil)
	require.Equal(t, 404, w.Code)
	require.JSONEq(t, `{"error":"文件不存在"}`, w.Body.String())
}

func TestWorkspaceDownloadHTTPFeatures(t *testing.T) {
	api, root, token := workspaceAPI(t)
	name := "报告.txt"
	require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte("0123456789"), 0o644))
	for _, tc := range []struct {
		name, method, header, value string
		status                      int
		body                        string
	}{
		{"range", "GET", "Range", "bytes=2-5", 206, "2345"},
		{"head", "HEAD", "", "", 200, ""},
		{"not modified", "GET", "If-Modified-Since", "Wed, 31 Dec 2098 23:59:59 GMT", 304, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, "/api/workspace/download?path="+url.QueryEscape(name), nil)
			r.Header.Set("Authorization", "Bearer "+token)
			if tc.header != "" {
				r.Header.Set(tc.header, tc.value)
			}
			w := httptest.NewRecorder()
			api.ServeHTTP(w, r)
			require.Equal(t, tc.status, w.Code)
			require.Equal(t, tc.body, w.Body.String())
			require.Contains(t, w.Header().Get("Content-Disposition"), "filename*=UTF-8''"+url.PathEscape(name))
			if tc.name == "range" {
				require.Equal(t, "bytes 2-5/10", w.Header().Get("Content-Range"))
			}
		})
	}
}

func TestWorkspaceUploadKeepsPartialSuccess(t *testing.T) {
	api, root, token := workspaceAPI(t)
	require.NoError(t, os.Mkdir(filepath.Join(root, "directory"), 0o755))
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for _, name := range []string{"first.txt", "directory", "last.txt"} {
		part, err := writer.CreateFormFile("file", name)
		require.NoError(t, err)
		_, err = io.WriteString(part, "uploaded")
		require.NoError(t, err)
	}
	require.NoError(t, writer.Close())
	r := httptest.NewRequest("POST", "/api/workspace/upload", &body)
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", writer.FormDataContentType())
	w := httptest.NewRecorder()
	api.ServeHTTP(w, r)
	require.Equal(t, 500, w.Code)
	data, err := os.ReadFile(filepath.Join(root, "first.txt"))
	require.NoError(t, err)
	require.Equal(t, "uploaded", string(data))
	_, err = os.Stat(filepath.Join(root, "last.txt"))
	require.ErrorIs(t, err, os.ErrNotExist)
}
