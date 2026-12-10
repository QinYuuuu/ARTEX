package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	authbuilder "github.com/Autumn-27/artex/builder/auth"
	"github.com/stretchr/testify/require"
)

func TestTokenSourcePrecedence(t *testing.T) {
	for _, tc := range []struct{ header, cookie, query, want string }{
		{"Bearer header", "cookie", "query", "header"},
		{"Basic other", "cookie", "query", "cookie"},
		{"", "", "query", "query"},
		{"Bearer ", "cookie", "query", ""},
		{"bearer lower", "", "query", "query"},
		{"", "", "", ""},
	} {
		r := httptest.NewRequest("GET", "/api/test?token="+tc.query, nil)
		r.Header.Set("Authorization", tc.header)
		r.AddCookie(&http.Cookie{Name: "artex_token", Value: tc.cookie})
		require.Equal(t, tc.want, ExtractToken(r))
	}
}

func TestRequireAuth(t *testing.T) {
	key := []byte("middleware-test-signing-key-32-bytes")
	token, err := authbuilder.Sign(key)
	require.NoError(t, err)
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	h := RequireAuth(key, next)
	for _, tc := range []struct {
		path, source, token string
		status              int
		message             string
	}{
		{"/api/health", "", "", 204, ""},
		{"/api/auth/status", "", "", 204, ""},
		{"/api/auth/init", "", "", 204, ""},
		{"/api/auth/change-password", "", "", 204, ""}, // Endpoint authenticates itself.
		{"/api/tasks", "", "", 401, "未授权"},
		{"/api/auth", "", "", 401, "未授权"},
		{"/api/health/extra", "", "", 401, "未授权"},
		{"/api/tasks", "header", "invalid", 401, "token 无效或已过期"},
		{"/api/tasks", "header", token, 204, ""},
		{"/api/tasks", "cookie", token, 204, ""},
		{"/api/tasks", "query", token, 204, ""},
	} {
		r := httptest.NewRequest("GET", tc.path, nil)
		switch tc.source {
		case "header":
			r.Header.Set("Authorization", "Bearer "+tc.token)
		case "cookie":
			r.AddCookie(&http.Cookie{Name: "artex_token", Value: tc.token})
		case "query":
			q := r.URL.Query()
			q.Set("token", tc.token)
			r.URL.RawQuery = q.Encode()
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		require.Equal(t, tc.status, w.Code, tc.path)
		if tc.message != "" {
			require.JSONEq(t, `{"error":"`+tc.message+`"}`, w.Body.String())
		}
	}
}
