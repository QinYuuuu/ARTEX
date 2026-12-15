package intercept

import (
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
	if !h.assetsReady(w, r) {
		return
	}
	taskID, ok := pathInt(w, r, "id", "task")
	if !ok {
		return
	}
	rules, err := h.assets.ListTaskRules(r.Context(), taskID)
	respond(w, map[string]any{"rules": rules}, err)
}

func (h *Handler) TaskCreateRule(w http.ResponseWriter, r *http.Request) {
	if !h.assetsReady(w, r) {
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
	rule, err := h.assets.CreateTaskRule(r.Context(), taskID, in)
	respond(w, rule, err)
}

func (h *Handler) TaskUpdateRule(w http.ResponseWriter, r *http.Request) {
	if !h.assetsReady(w, r) {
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
	rule, err := h.assets.UpdateTaskRule(r.Context(), taskID, ruleID, in)
	respond(w, rule, err)
}

func (h *Handler) TaskDeleteRule(w http.ResponseWriter, r *http.Request) {
	if !h.assetsReady(w, r) {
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
	deleted, err := h.assets.DeleteTaskRule(r.Context(), taskID, ruleID)
	respond(w, map[string]any{"deleted": deleted}, err)
}

func (h *Handler) TaskToggleRule(w http.ResponseWriter, r *http.Request) {
	if !h.assetsReady(w, r) {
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
	if !decode(w, r, &in) {
		return
	}
	err := h.assets.ToggleTaskRule(r.Context(), taskID, ruleID, in.Enabled)
	respond(w, map[string]any{"ok": true, "enabled": in.Enabled}, err)
}
