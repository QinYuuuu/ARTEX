package tasks

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
)

func (h *Handler) ListGoals(w http.ResponseWriter, r *http.Request) {
	out, err := h.tasks.ListGoals(r.Context(), r.PathValue("id"))
	respond(w, map[string]any{"goals": out}, err)
}

func (h *Handler) AddGoal(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	release, err := h.tasks.PrepareGoal(r.Context(), id, "add")
	if err != nil {
		respond(w, nil, err)
		return
	}
	defer release()
	var request dto.GoalInput
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	out, err := h.tasks.AddGoal(r.Context(), id, request)
	respond(w, out, err)
}

func (h *Handler) EditGoal(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	release, err := h.tasks.PrepareGoal(r.Context(), id, "edit")
	if err != nil {
		respond(w, nil, err)
		return
	}
	defer release()
	gid, err := strconv.ParseInt(r.PathValue("gid"), 10, 64)
	if err != nil || gid <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad goal id"})
		return
	}
	var request dto.GoalInput
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	out, err := h.tasks.EditGoal(r.Context(), id, gid, request)
	respond(w, out, err)
}

func (h *Handler) DeleteGoal(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	release, err := h.tasks.PrepareGoal(r.Context(), id, "delete")
	if err != nil {
		respond(w, nil, err)
		return
	}
	defer release()
	gid, err := strconv.ParseInt(r.PathValue("gid"), 10, 64)
	if err != nil || gid <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad goal id"})
		return
	}
	if err := h.tasks.DeleteGoal(r.Context(), id, gid); err != nil {
		respond(w, nil, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
