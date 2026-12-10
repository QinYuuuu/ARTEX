package router

import (
	"github.com/Autumn-27/artex/api/handler"
	"net/http"
)

func registerAuthRoutes(mux *http.ServeMux, h handler.AuthHandler) {
	mux.HandleFunc("GET /api/auth/status", h.Status)
	mux.HandleFunc("POST /api/auth/init", h.Init)
	mux.HandleFunc("POST /api/auth/login", h.Login)
	mux.HandleFunc("POST /api/auth/change-password", h.ChangePassword)
}
