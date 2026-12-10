// Package assetsync implements the asset synchronization HTTP protocol.
package assetsync

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	synccomponent "github.com/Autumn-27/artex/component/assetsync"
	"github.com/Autumn-27/artex/config"
)

type Handler struct{ sync component.AssetSync }

func New(cfg *config.Config) (*Handler, error) {
	service, err := synccomponent.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{sync: service}, nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	var app *apperrors.Error
	if errors.As(err, &app) {
		switch app.Kind {
		case apperrors.Invalid:
			status = http.StatusBadRequest
		case apperrors.Unavailable:
			status = http.StatusServiceUnavailable
		case apperrors.Upstream:
			status = http.StatusBadGateway
		}
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func respond(w http.ResponseWriter, out any, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) ready(w http.ResponseWriter, r *http.Request) bool {
	if err := h.sync.Ready(r.Context()); err != nil {
		writeError(w, err)
		return false
	}
	return true
}

func queryInt(r *http.Request, key string, fallback int) int {
	if value := r.URL.Query().Get(key); value != "" {
		if n, err := strconv.Atoi(value); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}

func listQuery(r *http.Request) dto.AssetSyncQuery {
	return dto.AssetSyncQuery{Page: queryInt(r, "page", 1), Size: queryInt(r, "size", 50), Search: r.URL.Query().Get("search")}
}

func (h *Handler) Status(w http.ResponseWriter, r *http.Request) {
	out, err := h.sync.Status(r.Context())
	respond(w, out, err)
}

func (h *Handler) Configure(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	var in dto.AssetSyncDatasource
	// Preserve the existing permissive decoder: empty or invalid bodies still
	// configure a placeholder, including any fields decoded before a type error.
	_ = json.NewDecoder(r.Body).Decode(&in)
	out, err := h.sync.Configure(r.Context(), in)
	respond(w, out, err)
}

func (h *Handler) Projects(w http.ResponseWriter, r *http.Request) {
	out, err := h.sync.Projects(r.Context(), listQuery(r))
	respond(w, out, err)
}

func (h *Handler) Tasks(w http.ResponseWriter, r *http.Request) {
	out, err := h.sync.Tasks(r.Context(), listQuery(r))
	respond(w, out, err)
}

func (h *Handler) Run(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	var in dto.AssetSyncInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, "invalid JSON: "+err.Error()))
		return
	}
	out, err := h.sync.Run(r.Context(), in)
	respond(w, out, err)
}
