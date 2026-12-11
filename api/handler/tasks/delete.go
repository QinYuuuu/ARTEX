package tasks

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/Autumn-27/artex/common/dto"
)

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	id, err := h.tasks.PrepareDelete(r.Context(), r.PathValue("id"))
	if err != nil {
		respond(w, nil, err)
		return
	}
	var opts dto.TaskDeleteOptions
	if err := json.NewDecoder(r.Body).Decode(&opts); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON: " + err.Error()})
		return
	}
	out, err := h.tasks.Delete(r.Context(), id, opts)
	respond(w, out, err)
}
