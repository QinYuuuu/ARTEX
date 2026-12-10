package auth

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	authbuilder "github.com/Autumn-27/artex/builder/auth"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

var testKey = []byte("auth-handler-test-signing-key-32")

func TestStatusContract(t *testing.T) {
	for _, initialized := range []bool{false, true} {
		m := mocks.NewMockAuth(t)
		h := &Handler{auth: m}
		m.On("Status", mock.Anything).Return(dto.AuthStatus{Initialized: initialized}, nil).Once()
		w := httptest.NewRecorder()
		h.Status(w, httptest.NewRequest("GET", "/api/auth/status", nil))
		require.Equal(t, 200, w.Code)
		require.Equal(t, "application/json", w.Header().Get("Content-Type"))
		if initialized {
			require.JSONEq(t, `{"initialized":true}`, w.Body.String())
		} else {
			require.JSONEq(t, `{"initialized":false}`, w.Body.String())
		}
	}
}

func TestErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{
		{apperrors.New(apperrors.Invalid, "invalid"), 400},
		{apperrors.New(apperrors.Unauthorized, "unauthorized"), 401},
		{apperrors.New(apperrors.Forbidden, "forbidden"), 403},
		{apperrors.New(apperrors.Unavailable, "数据源暂时不可用，请稍后重试"), 503},
		{errors.New("保存失败: closed pool"), 500},
	} {
		m := mocks.NewMockAuth(t)
		h := &Handler{auth: m}
		m.On("Status", mock.Anything).Return(dto.AuthStatus{}, tc.err).Once()
		w := httptest.NewRecorder()
		h.Status(w, httptest.NewRequest("GET", "/api/auth/status", nil))
		require.Equal(t, tc.status, w.Code)
		require.JSONEq(t, `{"error":"`+tc.err.Error()+`"}`, w.Body.String())
		require.NotContains(t, w.Body.String(), "initialized")
	}
}

func TestInitReadBeforeDecode(t *testing.T) {
	for _, tc := range []struct {
		kind    apperrors.Kind
		message string
		status  int
	}{
		{apperrors.Unavailable, "数据源暂时不可用，请稍后重试", 503},
		{apperrors.Forbidden, "密码已设置", 403},
	} {
		m := mocks.NewMockAuth(t)
		h := &Handler{auth: m}
		m.On("CheckInitialization", mock.Anything).Return(apperrors.New(tc.kind, tc.message)).Once()
		w := httptest.NewRecorder()
		h.Init(w, httptest.NewRequest("POST", "/api/auth/init", strings.NewReader("invalid json")))
		require.Equal(t, tc.status, w.Code)
		require.NotContains(t, w.Body.String(), "token")
	}
}

func TestInitDecoding(t *testing.T) {
	for _, body := range []string{`{"password":"password","unknown":true}`, `{"password":"password"} {}`} {
		m := mocks.NewMockAuth(t)
		h := &Handler{auth: m}
		m.On("CheckInitialization", mock.Anything).Return(nil).Once()
		m.On("Initialize", mock.Anything, "password").Return(dto.AuthToken{Token: "issued"}, nil).Once()
		w := httptest.NewRecorder()
		h.Init(w, httptest.NewRequest("POST", "/api/auth/init", strings.NewReader(body)))
		require.Equal(t, 200, w.Code)
		require.JSONEq(t, `{"token":"issued"}`, w.Body.String())
	}
	for _, body := range []string{``, `{`, `{"password":1}`} {
		m := mocks.NewMockAuth(t)
		h := &Handler{auth: m}
		m.On("CheckInitialization", mock.Anything).Return(nil).Once()
		w := httptest.NewRecorder()
		h.Init(w, httptest.NewRequest("POST", "/api/auth/init", strings.NewReader(body)))
		require.Equal(t, 400, w.Code)
		require.JSONEq(t, `{"error":"密码不能为空"}`, w.Body.String())
	}
	for _, body := range []string{`null`, `{}`, `{"password":null}`} {
		m := mocks.NewMockAuth(t)
		h := &Handler{auth: m}
		m.On("CheckInitialization", mock.Anything).Return(nil).Once()
		m.On("Initialize", mock.Anything, "").Return(dto.AuthToken{}, apperrors.New(apperrors.Invalid, "密码不能为空")).Once()
		w := httptest.NewRecorder()
		h.Init(w, httptest.NewRequest("POST", "/api/auth/init", strings.NewReader(body)))
		require.Equal(t, 400, w.Code)
		require.JSONEq(t, `{"error":"密码不能为空"}`, w.Body.String())
	}
}

func TestLoginProtocol(t *testing.T) {
	for _, body := range []string{`{"username":"ARTEX","password":"password"}`, `{"username":"ARTEX","password":"password"} {}`} {
		m := mocks.NewMockAuth(t)
		h := &Handler{auth: m}
		m.On("Ready", mock.Anything).Return(nil).Once()
		m.On("Login", mock.Anything, dto.AuthLogin{Username: "ARTEX", Password: "password"}).Return(dto.AuthToken{Token: "issued"}, nil).Once()
		w := httptest.NewRecorder()
		h.Login(w, httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(body)))
		require.Equal(t, 200, w.Code)
		require.JSONEq(t, `{"token":"issued"}`, w.Body.String())
	}
	m := mocks.NewMockAuth(t)
	h := &Handler{auth: m}
	m.On("Ready", mock.Anything).Return(nil).Once()
	w := httptest.NewRecorder()
	h.Login(w, httptest.NewRequest("POST", "/api/auth/login", strings.NewReader("{")))
	require.Equal(t, 400, w.Code)
	require.JSONEq(t, `{"error":"请求格式错误"}`, w.Body.String())
}

func TestChangePasswordAuthenticationAndDecoding(t *testing.T) {
	token, err := authbuilder.Sign(testKey)
	require.NoError(t, err)
	for _, tc := range []struct {
		name, token, body string
		status            int
		response          string
	}{
		{"missing token", "", "{", 401, `{"error":"未授权"}`},
		{"invalid token", "invalid", "{}", 401, `{"error":"未授权"}`},
		{"invalid JSON", token, "{", 400, `{"error":"请求格式错误"}`},
		{"success", token, `{"old_password":"old","new_password":"new-password"}`, 200, `{"ok":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := mocks.NewMockAuth(t)
			h := &Handler{auth: m, key: testKey}
			m.On("Ready", mock.Anything).Return(nil).Once()
			if tc.status == 200 {
				m.On("ChangePassword", mock.Anything, dto.AuthPasswordChange{OldPassword: "old", NewPassword: "new-password"}).Return(nil).Once()
			}
			r := httptest.NewRequest("POST", "/api/auth/change-password", strings.NewReader(tc.body))
			r.Header.Set("Authorization", "Bearer "+tc.token)
			w := httptest.NewRecorder()
			h.ChangePassword(w, r)
			require.Equal(t, tc.status, w.Code)
			require.JSONEq(t, tc.response, w.Body.String())
		})
	}
}

func TestDatabaseAvailabilityBeforeAuthenticationAndDecoding(t *testing.T) {
	for _, endpoint := range []string{"login", "change-password"} {
		m := mocks.NewMockAuth(t)
		h := &Handler{auth: m, key: testKey}
		m.On("Ready", mock.Anything).Return(apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")).Once()
		var fn http.HandlerFunc = h.Login
		if endpoint == "change-password" {
			fn = h.ChangePassword
		}
		w := httptest.NewRecorder()
		fn(w, httptest.NewRequest("POST", "/api/auth/"+endpoint, strings.NewReader("{")))
		require.Equal(t, 503, w.Code)
		require.JSONEq(t, `{"error":"管理后台数据源(PostgreSQL)未连接"}`, w.Body.String())
	}
}
