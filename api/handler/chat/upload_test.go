package chat

import (
	"bytes"
	"context"
	"errors"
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

func uploadRequest(t *testing.T, filename string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	if filename != "" {
		part, err := w.CreateFormFile("file", filename)
		require.NoError(t, err)
		_, err = part.Write([]byte("hello"))
		require.NoError(t, err)
	}
	require.NoError(t, w.Close())
	r := httptest.NewRequest("POST", "/api/chat/upload?scope=task&id=7", &body)
	r.Header.Set("Content-Type", w.FormDataContentType())
	return r
}

func TestUploadTemporaryFilesAndRelease(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "save failure"}[fail], func(t *testing.T) {
			tmpDir := t.TempDir()
			t.Setenv("TMPDIR", tmpDir)
			r := uploadRequest(t, "report.txt")
			service := mockcomponent.NewMockChat(t)
			target := dto.ChatUploadTarget{Directory: "workspace/uploads", TaskKey: "7"}
			service.EXPECT().PrepareUpload(r.Context(), "task", "7").Return(target, nil).Once()
			service.EXPECT().FinishUpload(r.Context(), target).Once()
			var staged string
			service.EXPECT().SaveUpload(r.Context(), target, mock.Anything).RunAndReturn(func(_ context.Context, _ dto.ChatUploadTarget, file dto.ChatUploadFile) (dto.ChatAttachment, error) {
				staged = file.TempPath
				require.Equal(t, "report.txt", file.Name)
				require.EqualValues(t, 5, file.Size)
				content, err := os.ReadFile(file.TempPath)
				require.NoError(t, err)
				require.Equal(t, "hello", string(content))
				if fail {
					return dto.ChatAttachment{}, errors.New("disk full")
				}
				return dto.ChatAttachment{Name: "report-1.txt", Path: "uploads/report-1.txt", Size: 5, Abs: "/workspace/uploads/report-1.txt"}, nil
			}).Once()
			w := httptest.NewRecorder()
			(&Handler{chat: service}).Upload(w, r)
			if fail {
				require.Equal(t, 500, w.Code)
				require.JSONEq(t, `{"error":"保存失败: disk full"}`, w.Body.String())
			} else {
				require.Equal(t, 200, w.Code)
				require.JSONEq(t, `{"attachments":[{"name":"report-1.txt","path":"uploads/report-1.txt","size":5,"abs":"/workspace/uploads/report-1.txt"}]}`, w.Body.String())
			}
			_, err := os.Stat(staged)
			require.True(t, os.IsNotExist(err))
			files, err := os.ReadDir(tmpDir)
			require.NoError(t, err)
			require.Empty(t, files)
		})
	}
}

func TestUploadReleasesOnMalformedAndEmptyForms(t *testing.T) {
	for _, r := range []*http.Request{
		httptest.NewRequest("POST", "/api/chat/upload?scope=task&id=7", strings.NewReader("bad multipart")),
		uploadRequest(t, ""),
	} {
		service := mockcomponent.NewMockChat(t)
		target := dto.ChatUploadTarget{TaskKey: "7"}
		service.EXPECT().PrepareUpload(r.Context(), "task", "7").Return(target, nil).Once()
		service.EXPECT().FinishUpload(r.Context(), target).Once()
		w := httptest.NewRecorder()
		(&Handler{chat: service}).Upload(w, r)
		require.Equal(t, 400, w.Code)
	}
}

func TestUploadPreflightBeforeMultipartParsing(t *testing.T) {
	r := httptest.NewRequest("POST", "/api/chat/upload?scope=task&id=7", strings.NewReader("bad multipart"))
	service := mockcomponent.NewMockChat(t)
	service.EXPECT().PrepareUpload(r.Context(), "task", "7").Return(dto.ChatUploadTarget{}, apperrors.New(apperrors.Conflict, "deleting")).Once()
	w := httptest.NewRecorder()
	(&Handler{chat: service}).Upload(w, r)
	require.Equal(t, 409, w.Code)
	require.JSONEq(t, `{"error":"deleting"}`, w.Body.String())
}

func TestUploadSkippedFilenameReturnsEmptyArray(t *testing.T) {
	r := uploadRequest(t, `bad\name.txt`)
	service := mockcomponent.NewMockChat(t)
	target := dto.ChatUploadTarget{TaskKey: "7"}
	service.EXPECT().PrepareUpload(r.Context(), "task", "7").Return(target, nil).Once()
	service.EXPECT().FinishUpload(r.Context(), target).Once()
	w := httptest.NewRecorder()
	(&Handler{chat: service}).Upload(w, r)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"attachments":[]}`, w.Body.String())
}
