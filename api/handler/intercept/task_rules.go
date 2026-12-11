package intercept

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
)

func pathInt(w http.ResponseWriter, r *http.Request, name, kind string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, apperrors.New(apperrors.Invalid, "bad "+kind+" id"))
		return 0, false
	}
	return id, true
}

func (h *Handler) TaskListRules(w http.ResponseWriter, r *http.Request) {
	if err := h.taskRules.Ready(r.Context()); err != nil {
		writeError(w, err)
		return
	}
	taskID, ok := pathInt(w, r, "id", "task")
	if !ok {
		return
	}
	rules, err := h.taskRules.ListRules(r.Context(), taskID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": rules})
}

func (h *Handler) TaskCreateRule(w http.ResponseWriter, r *http.Request) {
	if err := h.taskRules.Ready(r.Context()); err != nil {
		writeError(w, err)
		return
	}
	taskID, ok := pathInt(w, r, "id", "task")
	if !ok {
		return
	}
	var in dto.TaskAssetInterceptRuleInput
	if !decode(w, r, &in) {
		return
	}
	rule, err := h.taskRules.CreateRule(r.Context(), taskID, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rule)
}

func (h *Handler) TaskUpdateRule(w http.ResponseWriter, r *http.Request) {
	if err := h.taskRules.Ready(r.Context()); err != nil {
		writeError(w, err)
		return
	}
	taskID, ok := pathInt(w, r, "id", "task")
	if !ok {
		return
	}
	ruleID, ok := pathInt(w, r, "rid", "rule")
	if !ok {
		return
	}
	var in dto.TaskAssetInterceptRuleInput
	if !decode(w, r, &in) {
		return
	}
	rule, err := h.taskRules.UpdateRule(r.Context(), taskID, ruleID, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rule)
}

func (h *Handler) TaskDeleteRule(w http.ResponseWriter, r *http.Request) {
	if err := h.taskRules.Ready(r.Context()); err != nil {
		writeError(w, err)
		return
	}
	taskID, ok := pathInt(w, r, "id", "task")
	if !ok {
		return
	}
	ruleID, ok := pathInt(w, r, "rid", "rule")
	if !ok {
		return
	}
	deleted, err := h.taskRules.DeleteRule(r.Context(), taskID, ruleID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": deleted})
}

func (h *Handler) TaskToggleRule(w http.ResponseWriter, r *http.Request) {
	if err := h.taskRules.Ready(r.Context()); err != nil {
		writeError(w, err)
		return
	}
	taskID, ok := pathInt(w, r, "id", "task")
	if !ok {
		return
	}
	ruleID, ok := pathInt(w, r, "rid", "rule")
	if !ok {
		return
	}
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, err.Error()))
		return
	}
	if err := h.taskRules.ToggleRule(r.Context(), taskID, ruleID, in.Enabled); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "enabled": in.Enabled})
}
