// Package settings implements the runtime settings HTTP protocol.
package settings

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	settingscomponent "github.com/Autumn-27/artex/component/settings"
	"github.com/Autumn-27/artex/config"
)

type Handler struct{ settings component.Settings }

func New(cfg *config.Config) (*Handler, error) {
	service, err := settingscomponent.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{settings: service}, nil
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
		}
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	out, err := h.settings.Get(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	var in dto.SettingsPatch
	// Preserve the original decoder, including null and trailing JSON behavior.
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, err.Error()))
		return
	}
	out, err := h.settings.Update(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) TestWebSearch(w http.ResponseWriter, r *http.Request) {
	var in dto.WebSearchTestInput
	// Empty bodies are accepted; malformed JSON remains a protocol error.
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil && err != io.EOF {
		writeError(w, apperrors.New(apperrors.Invalid, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, h.settings.TestWebSearch(r.Context(), in))
}
