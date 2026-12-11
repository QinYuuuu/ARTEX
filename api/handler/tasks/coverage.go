package tasks

import (
	"net/http"
	"strconv"
)

func (h *Handler) Coverage(w http.ResponseWriter, r *http.Request) {
	out, err := h.tasks.Coverage(r.Context(), r.PathValue("id"))
	respond(w, out, err)
}

func (h *Handler) CoverageGraph(w http.ResponseWriter, r *http.Request) {
	out, err := h.tasks.CoverageGraph(r.Context(), r.PathValue("id"))
	respond(w, out, err)
}

func (h *Handler) AssetRefs(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	// Preserve missing-task precedence over query parsing.
	if err := h.tasks.CheckExists(r.Context(), id); err != nil {
		respond(w, nil, err)
		return
	}
	assetID, _ := strconv.ParseInt(r.URL.Query().Get("asset_id"), 10, 64)
	if assetID <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "需要 asset_id"})
		return
	}
	out, err := h.tasks.AssetRefs(r.Context(), id, assetID)
	respond(w, out, err)
}

func (h *Handler) IntentAssets(w http.ResponseWriter, r *http.Request) {
	out, err := h.tasks.IntentAssets(r.Context(), r.PathValue("id"))
	respond(w, map[string]any{"assets": out}, err)
}
