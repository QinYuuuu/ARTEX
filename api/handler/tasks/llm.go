package tasks

import (
	"encoding/json"
	"net/http"

	"github.com/Autumn-27/artex/common/dto"
)

func (h *Handler) UpdateLLM(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	// Preserve missing-task precedence over body decoding.
	if err := h.tasks.CheckExists(r.Context(), id); err != nil {
		respond(w, nil, err)
		return
	}
	var request dto.TaskLLMPatch
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json: " + err.Error()})
		return
	}
	out, err := h.tasks.UpdateLLM(r.Context(), id, request)
	respond(w, out, err)
}

func (h *Handler) LLMResolution(w http.ResponseWriter, r *http.Request) {
	out, err := h.tasks.LLMResolution(r.Context(), r.PathValue("id"))
	respond(w, out, err)
}
