package updatecheck

import (
	"encoding/json"
	"net/http"

	"github.com/Autumn-27/artex/common/contracts"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/release"
)

type Handler struct {
	releases component.Release
}

func New() *Handler { return &Handler{releases: release.New()} }

// Check preserves the existing response contract: upstream errors are reported
// in the JSON body with HTTP 200, alongside current-version and boot details.
func (h *Handler) Check(w http.ResponseWriter, r *http.Request, in contracts.UpdateCheckInput) {
	out := h.releases.Check(r.Context(), in, r.URL.Query().Get("force") != "")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(out)
}
