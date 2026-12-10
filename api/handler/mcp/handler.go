// Package mcp implements the MCP management HTTP protocol.
package mcp

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	mcpcomponent "github.com/Autumn-27/artex/component/mcp"
	"github.com/Autumn-27/artex/config"
)

type Handler struct{ mcp component.MCP }

func New(cfg *config.Config) (*Handler, error) {
	service, err := mcpcomponent.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{mcp: service}, nil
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
		case apperrors.Unavailable:
			status = http.StatusServiceUnavailable
		case apperrors.Upstream:
			status = http.StatusBadGateway
		}
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func respond(w http.ResponseWriter, out any, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// Legacy paths ignored ParseInt's error, including returning saturated values on overflow.
func pathID(r *http.Request) int64 { id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64); return id }

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	out, err := h.mcp.List(r.Context())
	respond(w, map[string]any{"servers": out}, err)
}

func (h *Handler) Save(w http.ResponseWriter, r *http.Request) {
	if err := h.mcp.Ready(r.Context()); err != nil {
		writeError(w, err)
		return
	}
	var in dto.MCPServer
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, err.Error()))
		return
	}
	id, err := h.mcp.Save(r.Context(), in)
	respond(w, map[string]int64{"id": id}, err)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	id := pathID(r)
	err := h.mcp.Delete(r.Context(), id)
	respond(w, map[string]int64{"deleted": id}, err)
}

func (h *Handler) Tools(w http.ResponseWriter, r *http.Request) {
	out, err := h.mcp.Tools(r.Context(), pathID(r))
	respond(w, map[string]any{"tools": out}, err)
}

func (h *Handler) Refresh(w http.ResponseWriter, r *http.Request) {
	out, err := h.mcp.Refresh(r.Context(), pathID(r))
	respond(w, map[string]any{"tools": out}, err)
}
