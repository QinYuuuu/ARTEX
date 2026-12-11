package server

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestChatUploadHTTPUsesExistingRuntimeAndFiles(t *testing.T) {
	root := t.TempDir()
	tmpDir := t.TempDir()
	t.Setenv("TMPDIR", tmpDir)
	m := &Manager{dir: root, taskRuntime: registryForTest(map[string]*Task{"7": {ID: "7"}}, "")}
	s := &Server{m: m, engine: NewEngine(m)}
	h := chatHandlerForTest(t, s)
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for _, text := range []string{"first", "second"} {
		part, err := form.CreateFormFile("file", "report.txt")
		require.NoError(t, err)
		_, err = part.Write([]byte(text))
		require.NoError(t, err)
	}
	require.NoError(t, form.Close())
	r := httptest.NewRequest("POST", "/api/chat/upload?scope=task&id=7", &body)
	r.Header.Set("Content-Type", form.FormDataContentType())
	w := httptest.NewRecorder()
	h.Upload(w, r)
	require.Equal(t, 200, w.Code, w.Body.String())
	var out struct {
		Attachments []dto.ChatAttachment `json:"attachments"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	require.Len(t, out.Attachments, 2)
	for i, name := range []string{"report.txt", "report-1.txt"} {
		require.Equal(t, name, out.Attachments[i].Name)
		require.Equal(t, filepath.Join(root, "tasks", "7", "uploads", name), out.Attachments[i].Abs)
		data, err := os.ReadFile(out.Attachments[i].Abs)
		require.NoError(t, err)
		require.Equal(t, []string{"first", "second"}[i], string(data))
	}
	require.Zero(t, s.engine.inflightCount("7"))
	files, err := os.ReadDir(tmpDir)
	require.NoError(t, err)
	require.Empty(t, files)

	// A parse failure must also release admission, allowing deletion to finish.
	w = httptest.NewRecorder()
	h.Upload(w, httptest.NewRequest("POST", "/api/chat/upload?scope=task&id=7", nil))
	require.Equal(t, 400, w.Code)
	require.Zero(t, s.engine.inflightCount("7"))
}
