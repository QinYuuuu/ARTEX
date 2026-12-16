// Package visibility implements the Agent-resource visibility HTTP protocol.
package visibility

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/api/httpbase"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/agentconfigs"
	"github.com/Autumn-27/artex/config"
)

type Handler struct{ agents component.AgentConfigs }

func New(cfg *config.Config) (*Handler, error) {
	service, err := agentconfigs.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{agents: service}, nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	httpbase.WriteJSON(w, status, value)
}

func writeError(w http.ResponseWriter, err error) {
	httpbase.WriteError(w, err, apperrors.Invalid, apperrors.NotFound, apperrors.Unavailable)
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
	id, err := h.agents.PrepareAgentVisibility(r.Context(), r.PathValue("key"))
	if err != nil {
		writeError(w, err)
		return
	}
	out, err := h.agents.AgentVisibility(r.Context(), id)
	respond(w, out, err)
}

func (h *Handler) SetAgent(w http.ResponseWriter, r *http.Request) {
	id, err := h.agents.PrepareAgentVisibility(r.Context(), r.PathValue("key"))
	if err != nil {
		writeError(w, err)
		return
	}
	var in dto.AgentVisibility
	if !decode(w, r, &in) {
		return
	}
	err = h.agents.SetAgentVisibility(r.Context(), id, in)
	respond(w, map[string]bool{"ok": true}, err)
}

func (h *Handler) MCP(w http.ResponseWriter, r *http.Request) {
	// Preserve legacy parsing, including zero for malformed IDs and saturation
	// on overflow; this migration does not introduce new request validation.
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	out, err := h.agents.MCPVisibility(r.Context(), id)
	respond(w, map[string]any{"agents": out}, err)
}

func (h *Handler) SetMCP(w http.ResponseWriter, r *http.Request) {
	if err := h.agents.Ready(r.Context()); err != nil {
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
	err := h.agents.SetMCPVisibility(r.Context(), dto.MCPVisibilityChange{AgentID: in.AgentID, ResourceID: in.ResourceID, Visible: in.Visible})
	respond(w, map[string]bool{"ok": true}, err)
}

func (h *Handler) Skill(w http.ResponseWriter, r *http.Request) {
	out, err := h.agents.SkillVisibility(r.Context(), r.PathValue("name"))
	respond(w, map[string]any{"agents": out}, err)
}

func (h *Handler) SetSkill(w http.ResponseWriter, r *http.Request) {
	if err := h.agents.Ready(r.Context()); err != nil {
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
	err := h.agents.SetSkillVisibility(r.Context(), dto.SkillVisibilityChange{AgentID: in.AgentID, SkillName: in.SkillName, Visible: in.Visible})
	respond(w, map[string]bool{"ok": true}, err)
}
