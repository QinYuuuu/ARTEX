// Package tool implements the tool catalog HTTP protocol.
package tool

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	toolcomponent "github.com/Autumn-27/artex/component/tool"
	"github.com/Autumn-27/artex/config"
)

type Handler struct{ tools component.Tool }

func New(cfg *config.Config) (*Handler, error) {
	service, err := toolcomponent.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{tools: service}, nil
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
		case apperrors.NotFound:
			status = http.StatusNotFound
		case apperrors.Conflict:
			status = http.StatusConflict
		case apperrors.Unavailable:
			status = http.StatusServiceUnavailable
		}
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func respond(w http.ResponseWriter, code int, value any, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, code, value)
}

func decode(w http.ResponseWriter, r *http.Request, value any) bool {
	if err := json.NewDecoder(r.Body).Decode(value); err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, err.Error()))
		return false
	}
	return true
}

func (h *Handler) ready(w http.ResponseWriter, r *http.Request) bool {
	if err := h.tools.Ready(r.Context()); err != nil {
		writeError(w, err)
		return false
	}
	return true
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	out, err := h.tools.List(r.Context())
	respond(w, 200, map[string]any{"tools": out}, err)
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	current, err := h.tools.PrepareUpdate(r.Context(), r.PathValue("key"), false)
	if err != nil {
		writeError(w, err)
		return
	}
	var in dto.ToolUpdate
	if !decode(w, r, &in) {
		return
	}
	err = h.tools.Update(r.Context(), current, in)
	respond(w, 200, map[string]bool{"ok": true}, err)
}

func (h *Handler) CreateCustom(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	var in dto.CustomToolInput
	if !decode(w, r, &in) {
		return
	}
	key, err := h.tools.CreateCustom(r.Context(), in)
	respond(w, 200, map[string]string{"key": key}, err)
}

func (h *Handler) UpdateCustom(w http.ResponseWriter, r *http.Request) {
	current, err := h.tools.PrepareUpdate(r.Context(), r.PathValue("key"), true)
	if err != nil {
		writeError(w, err)
		return
	}
	var in dto.CustomToolInput
	if !decode(w, r, &in) {
		return
	}
	err = h.tools.UpdateCustom(r.Context(), current, in)
	respond(w, 200, map[string]bool{"ok": true}, err)
}

func (h *Handler) DeleteCustom(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	err := h.tools.DeleteCustom(r.Context(), key)
	respond(w, 200, map[string]string{"deleted": key}, err)
}

func (h *Handler) Reset(w http.ResponseWriter, r *http.Request) {
	err := h.tools.Reset(r.Context(), r.PathValue("key"))
	respond(w, 200, map[string]bool{"ok": true}, err)
}

func (h *Handler) DetectPython(w http.ResponseWriter, r *http.Request) {
	path, err := h.tools.DetectPython(r.Context())
	respond(w, 200, map[string]string{"python_interpreter": path}, err)
}

func (h *Handler) TestCustom(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	var in dto.ToolTestInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, "无效的请求体"))
		return
	}
	out, err := h.tools.TestCustom(r.Context(), in)
	respond(w, 200, out, err)
}
