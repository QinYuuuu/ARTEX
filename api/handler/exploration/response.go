package exploration

import (
	"net/http"

	"github.com/Autumn-27/artex/api/httpbase"
	apperrors "github.com/Autumn-27/artex/common/errors"
)

func writeJSON(w http.ResponseWriter, status int, value any) {
	httpbase.WriteJSON(w, status, value)
}

func writeError(w http.ResponseWriter, err error) {
	httpbase.WriteError(w, err, apperrors.Invalid, apperrors.NotFound, apperrors.Conflict, apperrors.Forbidden, apperrors.Unprocessable, apperrors.Unavailable)
}

func respond(w http.ResponseWriter, code int, value any, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, code, value)
}
