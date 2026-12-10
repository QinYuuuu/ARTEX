package skill

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/config"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	legacy "github.com/Autumn-27/artex/internal/compat/skill"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestWriteCheckPrecedesBodyParsing(t *testing.T) {
	for _, action := range []string{"create", "upload", "meta", "mkdir", "write"} {
		t.Run(action, func(t *testing.T) {
			component := mockcomponent.NewMockSkill(t)
			component.EXPECT().CheckWrite(mock.Anything).Return(apperrors.New(apperrors.Conflict, "managed")).Once()
			h := &Handler{skills: component}
			handlers := map[string]http.HandlerFunc{"create": h.Create, "upload": h.Upload, "meta": h.UpdateMeta, "mkdir": h.CreateDir, "write": h.WriteFile}
			w := httptest.NewRecorder()
			handlers[action](w, httptest.NewRequest("POST", "/", strings.NewReader("bad JSON")))
			require.Equal(t, 409, w.Code)
			require.JSONEq(t, `{"error":"managed"}`, w.Body.String())
		})
	}
}

func TestResponseContracts(t *testing.T) {
	component := mockcomponent.NewMockSkill(t)
	h := &Handler{skills: component}
	component.EXPECT().List(mock.Anything).Return(dto.SkillList{Skills: []dto.SkillFileNode{}}, nil).Once()
	w := httptest.NewRecorder()
	h.List(w, httptest.NewRequest("GET", "/", nil))
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"skills":[],"read_only":false}`, w.Body.String())
	component.EXPECT().Usage(mock.Anything, "demo", 0).Return([]dto.SkillCall{}, nil).Once()
	r := httptest.NewRequest("GET", "/?limit=bad", nil)
	r.SetPathValue("name", "demo")
	w = httptest.NewRecorder()
	h.Usage(w, r)
	require.JSONEq(t, `{"calls":[]}`, w.Body.String())
	component.EXPECT().ListFiles(mock.Anything, "demo").Return([]string{"docs/", "docs/a.txt"}, nil).Once()
	w = httptest.NewRecorder()
	h.ListFiles(w, r)
	require.JSONEq(t, `{"files":["docs/","docs/a.txt"]}`, w.Body.String())
	component.EXPECT().CheckWrite(mock.Anything).Return(nil).Once()
	component.EXPECT().Create(mock.Anything, dto.SkillCreate{Name: "demo", Description: "desc"}).Return("demo", nil).Once()
	w = httptest.NewRecorder()
	h.Create(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"name":"demo","description":"desc"}`)))
	require.Equal(t, 201, w.Code)
	require.JSONEq(t, `{"name":"demo"}`, w.Body.String())
}

func TestErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code int
	}{
		{apperrors.New(apperrors.Invalid, "bad"), 400}, {apperrors.New(apperrors.NotFound, "missing"), 404},
		{apperrors.New(apperrors.Conflict, "busy"), 409}, {apperrors.New(apperrors.Unavailable, "offline"), 503}, {errors.New("failed"), 500},
	} {
		t.Run(tc.err.Error(), func(t *testing.T) {
			component := mockcomponent.NewMockSkill(t)
			component.EXPECT().GitSync(mock.Anything).Return(dto.SkillSyncStatus{}, tc.err).Once()
			w := httptest.NewRecorder()
			(&Handler{skills: component}).GitSync(w, httptest.NewRequest("POST", "/", nil))
			require.Equal(t, tc.code, w.Code)
		})
	}
	component := mockcomponent.NewMockSkill(t)
	component.EXPECT().GitSync(mock.Anything).Return(dto.SkillSyncStatus{Running: true}, nil).Once()
	w := httptest.NewRecorder()
	(&Handler{skills: component}).GitSync(w, httptest.NewRequest("POST", "/", nil))
	require.Equal(t, 202, w.Code)
}

func TestUploadProtocol(t *testing.T) {
	component := mockcomponent.NewMockSkill(t)
	h := &Handler{skills: component}
	component.EXPECT().CheckWrite(mock.Anything).Return(nil).Times(3)
	component.EXPECT().Upload(mock.Anything, dto.SkillUpload{Filename: "demo.zip", Data: []byte("archive"), Overwrite: true}).Return(dto.SkillInstalled{Name: "demo", Files: 2}, nil).Once()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	file, err := form.CreateFormFile("file", "demo.zip")
	require.NoError(t, err)
	_, err = io.WriteString(file, "archive")
	require.NoError(t, err)
	require.NoError(t, form.Close())
	r := httptest.NewRequest("POST", "/?overwrite=true", &body)
	r.Header.Set("Content-Type", form.FormDataContentType())
	w := httptest.NewRecorder()
	h.Upload(w, r)
	require.Equal(t, 201, w.Code)
	require.JSONEq(t, `{"name":"demo","files":2}`, w.Body.String())
	w = httptest.NewRecorder()
	h.Upload(w, httptest.NewRequest("POST", "/", nil))
	require.Equal(t, 400, w.Code)
	body.Reset()
	form = multipart.NewWriter(&body)
	file, err = form.CreateFormFile("file", "large.zip")
	require.NoError(t, err)
	_, err = io.Copy(file, io.LimitReader(zeroReader{}, maxSkillZipBytes))
	require.NoError(t, err)
	require.NoError(t, form.Close())
	r = httptest.NewRequest("POST", "/", &body)
	r.Header.Set("Content-Type", form.FormDataContentType())
	w = httptest.NewRecorder()
	h.Upload(w, r)
	require.Equal(t, 400, w.Code)
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestConstructorsReusePublishedRuntime(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name(), SkillDir: t.TempDir()}
	releaseDB, err := legacydb.Register(cfg, nil)
	require.NoError(t, err)
	t.Cleanup(releaseDB)
	starts := 0
	lifetime := t.Context()
	release, err := legacy.Register(cfg, legacy.Bindings{
		RootFunc:   func() string { return "snapshot" },
		StatusFunc: func() (dto.SkillSyncStatus, bool) { return dto.SkillSyncStatus{SkillRoot: "snapshot"}, true },
		StartFunc:  func() error { starts++; require.NoError(t, lifetime.Err()); return nil },
	})
	require.NoError(t, err)
	t.Cleanup(release)
	first, err := New(cfg)
	require.NoError(t, err)
	second, err := New(cfg)
	require.NoError(t, err)
	require.Zero(t, starts, "constructors must not start background work")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w := httptest.NewRecorder()
	first.GitSync(w, httptest.NewRequest("POST", "/", nil).WithContext(ctx))
	require.Equal(t, 202, w.Code)
	require.Equal(t, 1, starts)
	w = httptest.NewRecorder()
	second.GitStatus(w, httptest.NewRequest("GET", "/", nil))
	require.Equal(t, 200, w.Code)
	release()
	_, err = New(cfg)
	require.ErrorContains(t, err, "not initialized")
}
