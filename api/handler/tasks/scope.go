package tasks

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
)

func (h *Handler) ListScope(w http.ResponseWriter, r *http.Request) {
	out, err := h.tasks.ListScope(r.Context(), r.PathValue("id"))
	respond(w, map[string]any{"scope": out}, err)
}

func (h *Handler) AddScope(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	// Preserve task/asset readiness before body decoding.
	if err := h.tasks.PrepareAssets(r.Context(), id); err != nil {
		respond(w, nil, err)
		return
	}
	var request dto.TaskScopeAddInput
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	out, err := h.tasks.AddScope(r.Context(), id, request)
	respond(w, out, err)
}

func (h *Handler) DeleteScope(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := h.tasks.PrepareAssets(r.Context(), id); err != nil {
		respond(w, nil, err)
		return
	}
	scopeID, err := strconv.ParseInt(r.PathValue("sid"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid scope id"})
		return
	}
	if err := h.tasks.DeleteScope(r.Context(), id, scopeID); err != nil {
		respond(w, nil, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
