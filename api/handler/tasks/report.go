package tasks

import "net/http"

func (h *Handler) GetReport(w http.ResponseWriter, r *http.Request) {
	markdown, err := h.tasks.Report(r.Context(), r.URL.Query().Get("task"))
	if err != nil {
		respond(w, nil, err)
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(markdown))
}
