// Package auth implements the administrator authentication HTTP protocol.
package auth

import (
	"encoding/json"
	"errors"
	"github.com/Autumn-27/artex/api/middleware"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	authcomponent "github.com/Autumn-27/artex/component/auth"
	"github.com/Autumn-27/artex/config"
	"net/http"
)

type Handler struct {
	auth component.Auth
	key  []byte
}

func New(cfg *config.Config, key []byte) (*Handler, error) {
	service, err := authcomponent.New(cfg, key)
	if err != nil {
		return nil, err
	}
	return &Handler{auth: service, key: append([]byte(nil), key...)}, nil
}
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func writeError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	var app *apperrors.Error
	if errors.As(err, &app) {
		switch app.Kind {
		case apperrors.Invalid:
			status = http.StatusBadRequest
		case apperrors.Unauthorized:
			status = http.StatusUnauthorized
		case apperrors.Forbidden:
			status = http.StatusForbidden
		case apperrors.Unavailable:
			status = http.StatusServiceUnavailable
		}
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
func (h *Handler) Status(w http.ResponseWriter, r *http.Request) {
	out, err := h.auth.Status(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
func (h *Handler) Init(w http.ResponseWriter, r *http.Request) {
	// Preserve the fail-closed database read before decoding the request.
	if err := h.auth.CheckInitialization(r.Context()); err != nil {
		writeError(w, err)
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, "密码不能为空"))
		return
	}
	out, err := h.auth.Initialize(r.Context(), req.Password)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	if err := h.auth.Ready(r.Context()); err != nil {
		writeError(w, err)
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, "请求格式错误"))
		return
	}
	out, err := h.auth.Login(r.Context(), dto.AuthLogin{Username: req.Username, Password: req.Password})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
func (h *Handler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	if err := h.auth.Ready(r.Context()); err != nil {
		writeError(w, err)
		return
	}
	if !middleware.Authenticated(r, h.key) {
		writeError(w, apperrors.New(apperrors.Unauthorized, "未授权"))
		return
	}
	var req struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, "请求格式错误"))
		return
	}
	err := h.auth.ChangePassword(r.Context(), dto.AuthPasswordChange{OldPassword: req.OldPassword, NewPassword: req.NewPassword})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
