package tasks

import "net/http"

func (h *Handler) GetAudit(w http.ResponseWriter, r *http.Request) {
	audit := h.tasks.Audit(r.Context(), r.URL.Query().Get("task"))
	if audit == nil {
		writeJSON(w, http.StatusOK, []any{})
		return
	}
	writeJSON(w, http.StatusOK, audit)
}
