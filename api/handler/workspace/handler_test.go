package workspace

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestReadJSONContracts(t *testing.T) {
	empty := ""
	for _, tc := range []struct {
		name string
		out  dto.WorkspaceRead
		json string
	}{
		{"empty text", dto.WorkspaceRead{Path: "file", Content: &empty}, `{"path":"file","size":0,"binary":false,"content":""}`},
		{"binary", dto.WorkspaceRead{Path: "file", Size: 3, Binary: true}, `{"path":"file","size":3,"binary":true}`},
		{"large", dto.WorkspaceRead{Path: "file", Size: 2097153, Binary: true, TooLarge: true}, `{"path":"file","size":2097153,"binary":true,"too_large":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := mockcomponent.NewMockWorkspace(t)
			r := httptest.NewRequest("GET", "/api/workspace/read?path=file", nil)
			service.EXPECT().Read(r.Context(), "file").Return(tc.out, nil).Once()
			h := &Handler{workspace: service}
			w := httptest.NewRecorder()
			h.Read(w, r)
			require.Equal(t, 200, w.Code)
			require.Equal(t, "application/json", w.Header().Get("Content-Type"))
			require.JSONEq(t, tc.json, w.Body.String())
		})
	}
}

func TestListAndErrorResponses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
		json   string
	}{
		{"empty", nil, 200, `{"path":"","entries":[]}`},
		{"invalid", apperrors.New(apperrors.Invalid, "不是目录"), 400, `{"error":"不是目录"}`},
		{"missing", apperrors.New(apperrors.NotFound, "路径不存在"), 404, `{"error":"路径不存在"}`},
		{"storage", errors.New("read failed"), 500, `{"error":"read failed"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := mockcomponent.NewMockWorkspace(t)
			r := httptest.NewRequest("GET", "/api/workspace/list", nil)
			service.EXPECT().List(r.Context(), "").Return(dto.WorkspaceList{Entries: []dto.WorkspaceEntry{}}, tc.err).Once()
			w := httptest.NewRecorder()
			(&Handler{workspace: service}).List(w, r)
			require.Equal(t, tc.status, w.Code)
			require.JSONEq(t, tc.json, w.Body.String())
		})
	}
}

func TestMutationDecoding(t *testing.T) {
	service := mockcomponent.NewMockWorkspace(t)
	h := &Handler{workspace: service}
	for _, action := range []http.HandlerFunc{h.Write, h.Mkdir} {
		w := httptest.NewRecorder()
		action(w, httptest.NewRequest("POST", "/", strings.NewReader("{")))
		require.Equal(t, 400, w.Code)
	}
	service.EXPECT().Write(mock.Anything, " docs/file ", "hello").Return("docs/file", nil).Once()
	w := httptest.NewRecorder()
	h.Write(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"path":" docs/file ","content":"hello"}`)))
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"ok":true,"path":"docs/file"}`, w.Body.String())
	service.EXPECT().Mkdir(mock.Anything, "docs").Return("docs", nil).Once()
	w = httptest.NewRecorder()
	h.Mkdir(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"path":"docs"}`)))
	require.JSONEq(t, `{"ok":true,"path":"docs"}`, w.Body.String())
	service.EXPECT().Delete(mock.Anything, "docs").Return(nil).Once()
	w = httptest.NewRecorder()
	h.Delete(w, httptest.NewRequest("DELETE", "/?path=docs", nil))
	require.JSONEq(t, `{"ok":true}`, w.Body.String())
}

func multipartRequest(t *testing.T, size int64, names ...string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for _, name := range names {
		part, err := writer.CreateFormFile("file", name)
		require.NoError(t, err)
		_, err = io.CopyN(part, zeroReader{}, size)
		require.NoError(t, err)
	}
	require.NoError(t, writer.Close())
	r := httptest.NewRequest("POST", "/api/workspace/upload?path=docs", &body)
	r.Header.Set("Content-Type", writer.FormDataContentType())
	return r
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestUploadTemporaryFileCleanup(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "storage failure"}[fail], func(t *testing.T) {
			tmpDir := t.TempDir()
			t.Setenv("TMPDIR", tmpDir)
			// Exceed the multipart memory threshold to exercise spill-file cleanup.
			r := multipartRequest(t, (32<<20)+1, "report.txt")
			service := mockcomponent.NewMockWorkspace(t)
			service.EXPECT().PrepareUpload(r.Context(), "docs").Return("docs", nil).Once()
			service.EXPECT().SaveUpload(r.Context(), "docs", mock.Anything).RunAndReturn(func(_ context.Context, dir string, file dto.WorkspaceUploadFile) (bool, error) {
				require.Equal(t, "report.txt", file.Name)
				info, err := os.Stat(file.TempPath)
				require.NoError(t, err)
				require.Equal(t, int64((32<<20)+1), info.Size())
				if fail {
					return false, errors.New("save failed")
				}
				return true, nil
			}).Once()
			w := httptest.NewRecorder()
			(&Handler{workspace: service}).Upload(w, r)
			if fail {
				require.Equal(t, 500, w.Code)
				require.JSONEq(t, `{"error":"save failed"}`, w.Body.String())
			} else {
				require.Equal(t, 200, w.Code)
				require.JSONEq(t, `{"uploaded":1}`, w.Body.String())
			}
			entries, err := os.ReadDir(tmpDir)
			require.NoError(t, err)
			require.Empty(t, entries)
		})
	}
}

func TestUploadValidationAndSequentialFailure(t *testing.T) {
	t.Run("directory before multipart", func(t *testing.T) {
		service := mockcomponent.NewMockWorkspace(t)
		service.EXPECT().PrepareUpload(mock.Anything, "docs").Return("", apperrors.New(apperrors.Invalid, "目标目录不存在"))
		w := httptest.NewRecorder()
		(&Handler{workspace: service}).Upload(w, httptest.NewRequest("POST", "/?path=docs", strings.NewReader("invalid multipart")))
		require.Equal(t, 400, w.Code)
		require.JSONEq(t, `{"error":"目标目录不存在"}`, w.Body.String())
	})
	t.Run("missing files", func(t *testing.T) {
		service := mockcomponent.NewMockWorkspace(t)
		service.EXPECT().PrepareUpload(mock.Anything, "docs").Return("docs", nil)
		w := httptest.NewRecorder()
		(&Handler{workspace: service}).Upload(w, multipartRequest(t, 0))
		require.Equal(t, 400, w.Code)
		require.JSONEq(t, `{"error":"缺少上传文件(表单字段 file)"}`, w.Body.String())
	})
	t.Run("stop after first failure", func(t *testing.T) {
		tmpDir := t.TempDir()
		t.Setenv("TMPDIR", tmpDir)
		service := mockcomponent.NewMockWorkspace(t)
		service.EXPECT().PrepareUpload(mock.Anything, "docs").Return("docs", nil)
		var names []string
		service.EXPECT().SaveUpload(mock.Anything, "docs", mock.Anything).RunAndReturn(func(_ context.Context, _ string, file dto.WorkspaceUploadFile) (bool, error) {
			names = append(names, file.Name)
			if file.Name == "second" {
				return false, errors.New("save failed")
			}
			return true, nil
		}).Times(2)
		w := httptest.NewRecorder()
		(&Handler{workspace: service}).Upload(w, multipartRequest(t, 5, "first", "second", "third"))
		require.Equal(t, 500, w.Code)
		require.Equal(t, []string{"first", "second"}, names)
		entries, err := os.ReadDir(tmpDir)
		require.NoError(t, err)
		require.Empty(t, entries)
	})
}

func TestUploadBodyLimit(t *testing.T) {
	service := mockcomponent.NewMockWorkspace(t)
	service.EXPECT().PrepareUpload(mock.Anything, "").Return("", nil)
	// An invalid content type leaves the body unread, so the installed request
	// limit can be exercised without multipart buffering or temporary files.
	r := httptest.NewRequest("POST", "/", io.LimitReader(zeroReader{}, maxUpload+1))
	w := httptest.NewRecorder()
	(&Handler{workspace: service}).Upload(w, r)
	require.Equal(t, 400, w.Code)
	require.Contains(t, w.Body.String(), "解析上传失败或超出大小限制：")
	n, err := io.Copy(io.Discard, r.Body)
	var limitErr *http.MaxBytesError
	require.ErrorAs(t, err, &limitErr)
	require.Equal(t, int64(maxUpload), limitErr.Limit)
	require.Equal(t, int64(maxUpload), n)
}
