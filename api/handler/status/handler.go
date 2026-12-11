// Package status implements service health, statistics and maintenance HTTP endpoints.
package status

import (
	"net/http"

	"github.com/Autumn-27/artex/api/httpbase"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	statuscomponent "github.com/Autumn-27/artex/component/status"
	"github.com/Autumn-27/artex/config"
)

type Handler struct{ status component.Status }

func New(cfg *config.Config, version string) (*Handler, error) {
	service, err := statuscomponent.New(cfg, version)
	if err != nil {
		return nil, err
	}
	return &Handler{status: service}, nil
}

func (h *Handler) Health(w http.ResponseWriter, r *http.Request) {
	httpbase.WriteJSON(w, http.StatusOK, h.status.Health(r.Context()))
}

func (h *Handler) Stats(w http.ResponseWriter, r *http.Request) {
	out, err := h.status.Stats(r.Context(), r.URL.Query().Get("task"))
	if err != nil {
		httpbase.WriteError(w, err, apperrors.NotFound)
		return
	}
	httpbase.WriteJSON(w, http.StatusOK, out)
}
