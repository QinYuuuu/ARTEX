// Package httpbase provides shared HTTP response encoding and error mapping.
package httpbase

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	apperrors "github.com/Autumn-27/artex/common/errors"
)

func WriteJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// WriteError maps application errors and preserves the complete error message.
// Passing kinds restricts mapping to a legacy handler's existing error contract;
// without kinds, every known application error is mapped. Unrecognized errors
// always return HTTP 500.
func WriteError(w http.ResponseWriter, err error, kinds ...apperrors.Kind) {
	WriteJSON(w, errorStatus(err, kinds), map[string]string{"error": err.Error()})
}

func errorStatus(err error, kinds []apperrors.Kind) int {
	var app *apperrors.Error
	if !errors.As(err, &app) || app == nil || (len(kinds) > 0 && !slices.Contains(kinds, app.Kind)) {
		return http.StatusInternalServerError
	}
	switch app.Kind {
	case apperrors.Invalid:
		return http.StatusBadRequest
	case apperrors.NotFound:
		return http.StatusNotFound
	case apperrors.Conflict:
		return http.StatusConflict
	case apperrors.Unavailable:
		return http.StatusServiceUnavailable
	case apperrors.RateLimited:
		return http.StatusTooManyRequests
	case apperrors.Upstream:
		return http.StatusBadGateway
	case apperrors.Unauthorized:
		return http.StatusUnauthorized
	case apperrors.Forbidden:
		return http.StatusForbidden
	case apperrors.Gone:
		return http.StatusGone
	case apperrors.Unprocessable:
		return http.StatusUnprocessableEntity
	default:
		return http.StatusInternalServerError
	}
}
