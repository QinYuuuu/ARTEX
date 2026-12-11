package status

import (
	"net/http"

	"github.com/Autumn-27/artex/api/httpbase"
)

// GC preserves the placeholder endpoint; resource cleanup is not implemented.
func (h *Handler) GC(w http.ResponseWriter, r *http.Request) {
	httpbase.WriteJSON(w, http.StatusOK, map[string]any{"removed": 0})
}
