// Package llm implements the Agent management HTTP protocol.
package agents

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	agentscomponent "github.com/Autumn-27/artex/component/agents"
	"github.com/Autumn-27/artex/config"
)

type Handler struct{ agents component.Agents }

func New(cfg *config.Config) (*Handler, error) {
	service, err := agentscomponent.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{agents: service}, nil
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
	if err := h.agents.Ready(r.Context()); err != nil {
		writeError(w, err)
		return false
	}
	return true
}

func (h *Handler) prepare(w http.ResponseWriter, r *http.Request, action string) (dto.AgentTarget, bool) {
	a, err := h.agents.Prepare(r.Context(), r.PathValue("key"), action)
	if err != nil {
		writeError(w, err)
		return dto.AgentTarget{}, false
	}
	return a, true
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	out, err := h.agents.List(r.Context())
	respond(w, 200, map[string]any{"agents": out}, err)
}
func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	var in dto.AgentCreate
	if !decode(w, r, &in) {
		return
	}
	out, err := h.agents.Create(r.Context(), in)
	respond(w, 200, out, err)
}
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	out, err := h.agents.Get(r.Context(), r.PathValue("key"))
	respond(w, 200, out, err)
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	a, ok := h.prepare(w, r, "update")
	if !ok {
		return
	}
	var in dto.AgentMeta
	if !decode(w, r, &in) {
		return
	}
	err := h.agents.Update(r.Context(), a, in)
	respond(w, 200, map[string]bool{"ok": true}, err)
}

func (h *Handler) SavePrompt(w http.ResponseWriter, r *http.Request) {
	a, ok := h.prepare(w, r, "")
	if !ok {
		return
	}
	var in dto.AgentPromptInput
	if !decode(w, r, &in) {
		return
	}
	out, err := h.agents.SavePrompt(r.Context(), a, in)
	respond(w, 200, map[string]any{"version": out}, err)
}

func (h *Handler) SaveWrapup(w http.ResponseWriter, r *http.Request) {
	a, ok := h.prepare(w, r, "")
	if !ok {
		return
	}
	var in dto.AgentWrapupInput
	if !decode(w, r, &in) {
		return
	}
	err := h.agents.SaveWrapup(r.Context(), a, in)
	respond(w, 200, map[string]bool{"ok": true}, err)
}

func (h *Handler) SaveTaskTimeoutWrapup(w http.ResponseWriter, r *http.Request) {
	a, ok := h.prepare(w, r, "")
	if !ok {
		return
	}
	var in dto.AgentWrapupInput
	if !decode(w, r, &in) {
		return
	}
	err := h.agents.SaveTaskTimeoutWrapup(r.Context(), a, in)
	respond(w, 200, map[string]bool{"ok": true}, err)
}

func (h *Handler) CreateTrigger(w http.ResponseWriter, r *http.Request) {
	a, ok := h.prepare(w, r, "create_trigger")
	if !ok {
		return
	}
	var in dto.AgentTriggerInput
	if !decode(w, r, &in) {
		return
	}
	out, err := h.agents.CreateTrigger(r.Context(), a, in)
	respond(w, 200, out, err)
}

func (h *Handler) ResetPrompt(w http.ResponseWriter, r *http.Request) {
	a, ok := h.prepare(w, r, "")
	if !ok {
		return
	}
	out, err := h.agents.ResetPrompt(r.Context(), a)
	respond(w, 200, map[string]any{"version": out}, err)
}

func (h *Handler) PromptVersions(w http.ResponseWriter, r *http.Request) {
	a, ok := h.prepare(w, r, "")
	if !ok {
		return
	}
	out, err := h.agents.PromptVersions(r.Context(), a)
	respond(w, 200, map[string]any{"versions": out}, err)
}

func (h *Handler) PromptVars(w http.ResponseWriter, r *http.Request) {
	a, ok := h.prepare(w, r, "")
	if !ok {
		return
	}
	out, err := h.agents.PromptVars(r.Context(), a)
	respond(w, 200, map[string]any{"variables": out}, err)
}

func (h *Handler) ListTriggers(w http.ResponseWriter, r *http.Request) {
	a, ok := h.prepare(w, r, "")
	if !ok {
		return
	}
	out, err := h.agents.ListTriggers(r.Context(), a)
	respond(w, 200, map[string]any{"triggers": out}, err)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	a, ok := h.prepare(w, r, "delete")
	if !ok {
		return
	}
	err := h.agents.Delete(r.Context(), a)
	respond(w, 200, map[string]any{"deleted": a.Key}, err)
}

func (h *Handler) SaveConfig(w http.ResponseWriter, r *http.Request) {
	a, ok := h.prepare(w, r, "")
	if !ok {
		return
	}
	var in struct {
		dto.AgentConfigPatch
		LLMProfileID json.RawMessage `json:"llm_profile_id"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.LLMProfileID != nil {
		in.ProfilePresent = true
		if err := json.Unmarshal(in.LLMProfileID, &in.AgentConfigPatch.LLMProfileID); err != nil {
			writeError(w, apperrors.New(apperrors.Invalid, "llm_profile_id 格式错误"))
			return
		}
	}
	err := h.agents.SaveConfig(r.Context(), a, in.AgentConfigPatch)
	// Echo the requested budgets, including negatives, just as the old API did.
	out := map[string]any{"ok": true}
	if in.MaxTurns != nil {
		out["max_turns"] = *in.MaxTurns
	}
	if in.RunSeconds != nil {
		out["run_seconds"] = *in.RunSeconds
	}
	respond(w, 200, out, err)
}

func (h *Handler) PreviewPrompt(w http.ResponseWriter, r *http.Request) {
	a, ok := h.prepare(w, r, "")
	if !ok {
		return
	}
	var in dto.AgentPreviewInput
	// Preview deliberately accepts empty/malformed input and uses the active prompt.
	_ = json.NewDecoder(r.Body).Decode(&in)
	writeJSON(w, 200, h.agents.PreviewPrompt(r.Context(), a, in))
}

func (h *Handler) ResetWrapup(w http.ResponseWriter, r *http.Request) {
	a, ok := h.prepare(w, r, "")
	if !ok {
		return
	}
	out, err := h.agents.ResetWrapup(r.Context(), a)
	respond(w, 200, map[string]any{"ok": true, "wrapup_default": out.Prompt, "wrapup_max_turns_default": out.MaxTurns}, err)
}

func (h *Handler) ResetTaskTimeoutWrapup(w http.ResponseWriter, r *http.Request) {
	a, ok := h.prepare(w, r, "")
	if !ok {
		return
	}
	out, err := h.agents.ResetTaskTimeoutWrapup(r.Context(), a)
	respond(w, 200, map[string]any{"ok": true, "task_timeout_wrapup_default": out.Prompt, "task_timeout_wrapup_max_turns_default": out.MaxTurns}, err)
}

func (h *Handler) UpdateTrigger(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, "bad trigger id"))
		return
	}
	var in dto.AgentTriggerInput
	if !decode(w, r, &in) {
		return
	}
	err = h.agents.UpdateTrigger(r.Context(), id, in)
	respond(w, 200, map[string]bool{"ok": true}, err)
}

func (h *Handler) DeleteTrigger(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, "bad trigger id"))
		return
	}
	err = h.agents.DeleteTrigger(r.Context(), id)
	respond(w, 200, map[string]any{"deleted": id}, err)
}
