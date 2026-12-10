package tool

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/config"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	legacy "github.com/Autumn-27/artex/internal/compat/tool"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestToolHTTPContracts(t *testing.T) {
	service := mockcomponent.NewMockTool(t)
	h := &Handler{tools: service}
	service.EXPECT().List(mock.Anything).Return([]dto.Tool{}, nil).Once()
	w := httptest.NewRecorder()
	h.List(w, httptest.NewRequest("GET", "/", nil))
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"tools":[]}`, w.Body.String())
	service.EXPECT().Ready(mock.Anything).Return(nil).Twice()
	service.EXPECT().CreateCustom(mock.Anything, dto.CustomToolInput{Key: "demo", Kind: "shell"}).Return("demo", nil).Once()
	w = httptest.NewRecorder()
	h.CreateCustom(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"key":"demo","kind":"shell"}`)))
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"key":"demo"}`, w.Body.String())
	// Execution results remain HTTP 200, including runtime-reported errors.
	service.EXPECT().TestCustom(mock.Anything, dto.ToolTestInput{Kind: "http"}).Return(dto.ToolTestResult{Output: "result", IsError: true}, nil).Once()
	w = httptest.NewRecorder()
	h.TestCustom(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"kind":"http"}`)))
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"output":"result","is_error":true}`, w.Body.String())
	service.EXPECT().DetectPython(mock.Anything).Return("/example/python", nil).Once()
	w = httptest.NewRecorder()
	h.DetectPython(w, httptest.NewRequest("POST", "/", nil))
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"python_interpreter":"/example/python"}`, w.Body.String())
	service.EXPECT().DeleteCustom(mock.Anything, "demo").Return(nil).Once()
	r := httptest.NewRequest("DELETE", "/", nil)
	r.SetPathValue("key", "demo")
	w = httptest.NewRecorder()
	h.DeleteCustom(w, r)
	require.JSONEq(t, `{"deleted":"demo"}`, w.Body.String())
	service.EXPECT().Reset(mock.Anything, "demo").Return(nil).Once()
	w = httptest.NewRecorder()
	h.Reset(w, r)
	require.JSONEq(t, `{"ok":true}`, w.Body.String())
}

func TestToolLookupPrecedesDecoding(t *testing.T) {
	for _, custom := range []bool{false, true} {
		service := mockcomponent.NewMockTool(t)
		h := &Handler{tools: service}
		service.EXPECT().PrepareUpdate(mock.Anything, "demo", custom).Return(dto.Tool{}, apperrors.New(apperrors.NotFound, "missing")).Once()
		r := httptest.NewRequest("PUT", "/", strings.NewReader("invalid JSON"))
		r.SetPathValue("key", "demo")
		w := httptest.NewRecorder()
		if custom {
			h.UpdateCustom(w, r)
		} else {
			h.Update(w, r)
		}
		require.Equal(t, 404, w.Code)
		require.JSONEq(t, `{"error":"missing"}`, w.Body.String())
	}
}

func TestToolUpdateKeepsPathIdentity(t *testing.T) {
	service := mockcomponent.NewMockTool(t)
	h := &Handler{tools: service}
	current := dto.Tool{Key: "from_path"}
	service.EXPECT().PrepareUpdate(mock.Anything, "from_path", true).Return(current, nil).Once()
	service.EXPECT().UpdateCustom(mock.Anything, current, dto.CustomToolInput{Key: "from_body", Kind: "shell"}).Return(nil).Once()
	r := httptest.NewRequest("PUT", "/", strings.NewReader(`{"key":"from_body","kind":"shell"}`))
	r.SetPathValue("key", "from_path")
	w := httptest.NewRecorder()
	h.UpdateCustom(w, r)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"ok":true}`, w.Body.String())
	service.EXPECT().PrepareUpdate(mock.Anything, "from_path", false).Return(current, nil).Once()
	service.EXPECT().Update(mock.Anything, current, dto.ToolUpdate{Description: "updated"}).Return(nil).Once()
	r = httptest.NewRequest("PUT", "/", strings.NewReader(`{"description":"updated"}`))
	r.SetPathValue("key", "from_path")
	w = httptest.NewRecorder()
	h.Update(w, r)
	require.Equal(t, 200, w.Code)
}

func TestToolErrorsAndReadiness(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code int
	}{
		{apperrors.New(apperrors.Invalid, "bad"), 400}, {apperrors.New(apperrors.NotFound, "missing"), 404},
		{apperrors.New(apperrors.Conflict, "duplicate"), 409}, {apperrors.New(apperrors.Unavailable, "offline"), 503}, {errors.New("failed"), 500},
	} {
		t.Run(tc.err.Error(), func(t *testing.T) {
			service := mockcomponent.NewMockTool(t)
			service.EXPECT().DetectPython(mock.Anything).Return("", tc.err).Once()
			w := httptest.NewRecorder()
			(&Handler{tools: service}).DetectPython(w, httptest.NewRequest("POST", "/", nil))
			require.Equal(t, tc.code, w.Code)
		})
	}
	for _, test := range []bool{false, true} {
		service := mockcomponent.NewMockTool(t)
		h := &Handler{tools: service}
		service.EXPECT().Ready(mock.Anything).Return(apperrors.New(apperrors.Unavailable, "offline")).Once()
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/", strings.NewReader("bad JSON"))
		if test {
			h.TestCustom(w, r)
		} else {
			h.CreateCustom(w, r)
		}
		require.Equal(t, 503, w.Code)
	}
	service := mockcomponent.NewMockTool(t)
	service.EXPECT().Ready(mock.Anything).Return(nil).Once()
	w := httptest.NewRecorder()
	(&Handler{tools: service}).TestCustom(w, httptest.NewRequest("POST", "/", strings.NewReader("bad JSON")))
	require.Equal(t, 400, w.Code)
	require.JSONEq(t, `{"error":"无效的请求体"}`, w.Body.String())
}

func TestToolConstructorUsesPublishedResources(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	releaseDB, err := legacydb.Register(cfg, nil)
	require.NoError(t, err)
	t.Cleanup(releaseDB)
	release, err := legacy.Register(cfg, legacy.Bindings{
		DefaultsFunc: func(string) (dto.ToolDefaults, bool) {
			t.Fatal("constructor queried defaults")
			return dto.ToolDefaults{}, false
		},
		TestFunc: func(_ context.Context, _ dto.ToolTestInput) dto.ToolTestResult {
			t.Fatal("constructor started execution")
			return dto.ToolTestResult{}
		},
	})
	require.NoError(t, err)
	t.Cleanup(release)
	for range 2 {
		h, err := New(cfg)
		require.NoError(t, err)
		w := httptest.NewRecorder()
		h.List(w, httptest.NewRequest(http.MethodGet, "/", nil))
		require.Equal(t, 503, w.Code)
	}
	release()
	_, err = New(cfg)
	require.ErrorContains(t, err, "not initialized")
}
