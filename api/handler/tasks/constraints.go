package tasks

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
)

func (h *Handler) ListConstraints(w http.ResponseWriter, r *http.Request) {
	out, err := h.tasks.ListConstraints(r.Context(), r.PathValue("id"))
	respond(w, map[string]any{"constraints": out}, err)
}

func (h *Handler) AddConstraint(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	release, err := h.tasks.PrepareConstraint(r.Context(), id, "add")
	if err != nil {
		respond(w, nil, err)
		return
	}
	defer release()
	var request dto.ConstraintInput
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	out, err := h.tasks.AddConstraint(r.Context(), id, request)
	respond(w, out, err)
}

func (h *Handler) EditConstraint(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	release, err := h.tasks.PrepareConstraint(r.Context(), id, "edit")
	if err != nil {
		respond(w, nil, err)
		return
	}
	defer release()
	cid, err := strconv.ParseInt(r.PathValue("cid"), 10, 64)
	if err != nil || cid <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad constraint id"})
		return
	}
	var request dto.ConstraintInput
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	out, err := h.tasks.EditConstraint(r.Context(), id, cid, request)
	respond(w, out, err)
}

func (h *Handler) DeleteConstraint(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	release, err := h.tasks.PrepareConstraint(r.Context(), id, "delete")
	if err != nil {
		respond(w, nil, err)
		return
	}
	defer release()
	cid, err := strconv.ParseInt(r.PathValue("cid"), 10, 64)
	if err != nil || cid <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad constraint id"})
		return
	}
	if err := h.tasks.DeleteConstraint(r.Context(), id, cid); err != nil {
		respond(w, nil, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
