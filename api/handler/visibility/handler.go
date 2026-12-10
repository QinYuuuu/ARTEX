// Package visibility implements the Agent-resource visibility HTTP protocol.
package visibility

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	visibilitycomponent "github.com/Autumn-27/artex/component/visibility"
	"github.com/Autumn-27/artex/config"
)

type Handler struct{ visibility component.Visibility }

func New(cfg *config.Config) (*Handler, error) {
	service, err := visibilitycomponent.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{visibility: service}, nil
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

func decode(w http.ResponseWriter, r *http.Request, out any) bool {
	if err := json.NewDecoder(r.Body).Decode(out); err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, err.Error()))
		return false
	}
	return true
}

func (h *Handler) Agent(w http.ResponseWriter, r *http.Request) {
	id, err := h.visibility.PrepareAgent(r.Context(), r.PathValue("key"))
	if err != nil {
		writeError(w, err)
		return
	}
	out, err := h.visibility.Agent(r.Context(), id)
	respond(w, out, err)
}

func (h *Handler) SetAgent(w http.ResponseWriter, r *http.Request) {
	id, err := h.visibility.PrepareAgent(r.Context(), r.PathValue("key"))
	if err != nil {
		writeError(w, err)
		return
	}
	var in dto.AgentVisibility
	if !decode(w, r, &in) {
		return
	}
	err = h.visibility.SetAgent(r.Context(), id, in)
	respond(w, map[string]bool{"ok": true}, err)
}

func (h *Handler) MCP(w http.ResponseWriter, r *http.Request) {
	// Preserve legacy parsing, including zero for malformed IDs and saturation
	// on overflow; this migration does not introduce new request validation.
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	out, err := h.visibility.MCP(r.Context(), id)
	respond(w, map[string]any{"agents": out}, err)
}

func (h *Handler) SetMCP(w http.ResponseWriter, r *http.Request) {
	if err := h.visibility.Ready(r.Context()); err != nil {
		writeError(w, err)
		return
	}
	var in struct {
		AgentID    int64 `json:"agent_id,string"`
		ResourceID int64 `json:"resource_id"`
		Visible    bool  `json:"visible"`
	}
	if !decode(w, r, &in) {
		return
	}
	err := h.visibility.SetMCP(r.Context(), dto.MCPVisibilityChange{AgentID: in.AgentID, ResourceID: in.ResourceID, Visible: in.Visible})
	respond(w, map[string]bool{"ok": true}, err)
}

func (h *Handler) Skill(w http.ResponseWriter, r *http.Request) {
	out, err := h.visibility.Skill(r.Context(), r.PathValue("name"))
	respond(w, map[string]any{"agents": out}, err)
}

func (h *Handler) SetSkill(w http.ResponseWriter, r *http.Request) {
	if err := h.visibility.Ready(r.Context()); err != nil {
		writeError(w, err)
		return
	}
	var in struct {
		AgentID   int64  `json:"agent_id,string"`
		SkillName string `json:"skill_name"`
		Visible   bool   `json:"visible"`
	}
	if !decode(w, r, &in) {
		return
	}
	err := h.visibility.SetSkill(r.Context(), dto.SkillVisibilityChange{AgentID: in.AgentID, SkillName: in.SkillName, Visible: in.Visible})
	respond(w, map[string]bool{"ok": true}, err)
}
