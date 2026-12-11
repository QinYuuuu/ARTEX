package tasks

import (
	"encoding/json"
	"net/http"

	"github.com/Autumn-27/artex/common/dto"
)

const maxControlBatchRequestSize = 256 << 10

func (h *Handler) Control(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := h.tasks.CheckExists(r.Context(), id); err != nil {
		respond(w, nil, err)
		return
	}
	var request dto.TaskControlInput
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	out, err := h.tasks.Control(r.Context(), id, request.Action)
	respond(w, out, err)
}

func (h *Handler) ControlBatch(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBatchRequestSize)
	var request dto.TaskControlBatchInput
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json: " + err.Error()})
		return
	}
	out, err := h.tasks.ControlBatch(r.Context(), request)
	respond(w, out, err)
}
