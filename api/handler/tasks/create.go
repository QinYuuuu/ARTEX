package tasks

import (
	"encoding/json"
	"net/http"

	"github.com/Autumn-27/artex/common/dto"
)

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	var request dto.TaskCreate
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json: " + err.Error()})
		return
	}
	out, err := h.tasks.Create(r.Context(), request)
	if err != nil {
		respond(w, nil, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}
