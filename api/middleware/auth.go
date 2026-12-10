package middleware

import (
	"encoding/json"
	authbuilder "github.com/Autumn-27/artex/builder/auth"
	"net/http"
	"strings"
)

// ExtractToken preserves header, cookie, then SSE query parameter precedence.
func ExtractToken(r *http.Request) string {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		return strings.TrimPrefix(h, "Bearer ")
	}
	if c, err := r.Cookie("artex_token"); err == nil && c.Value != "" {
		return c.Value
	}
	return r.URL.Query().Get("token")
}

// Authenticated establishes the single administrator's identity for auth routes
// that are exempt from RequireAuth, including change-password.
func Authenticated(r *http.Request, key []byte) bool {
	return authbuilder.Verify(ExtractToken(r), key)
}

func RequireAuth(key []byte, next http.Handler) http.Handler {
	key = append([]byte(nil), key...)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/auth/") || r.URL.Path == "/api/health" {
			next.ServeHTTP(w, r)
			return
		}
		token := ExtractToken(r)
		message := ""
		if token == "" {
			message = "未授权"
		} else if !authbuilder.Verify(token, key) {
			message = "token 无效或已过期"
		}
		if message != "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
			return
		}
		next.ServeHTTP(w, r)
	})
}
