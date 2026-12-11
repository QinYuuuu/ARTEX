package httpbase

import (
	"errors"
	"fmt"
	"net/http/httptest"
	"testing"

	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/require"
)

func TestWriteError(t *testing.T) {
	for _, tc := range []struct {
		kind   apperrors.Kind
		status int
	}{
		{apperrors.Invalid, 400},
		{apperrors.Unauthorized, 401},
		{apperrors.Forbidden, 403},
		{apperrors.NotFound, 404},
		{apperrors.Conflict, 409},
		{apperrors.Gone, 410},
		{apperrors.Unprocessable, 422},
		{apperrors.RateLimited, 429},
		{apperrors.Upstream, 502},
		{apperrors.Unavailable, 503},
		{apperrors.Kind(255), 500},
	} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			for _, wrapped := range []bool{false, true} {
				err := apperrors.New(tc.kind, "failure")
				message := "failure"
				if wrapped {
					err = fmt.Errorf("operation: %w", err)
					message = "operation: failure"
				}
				w := httptest.NewRecorder()
				WriteError(w, err)
				require.Equal(t, tc.status, w.Code)
				require.Equal(t, "application/json", w.Header().Get("Content-Type"))
				require.JSONEq(t, `{"error":"`+message+`"}`, w.Body.String())
			}
		})
	}
}

func TestWriteErrorPreservesRestrictedMappings(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
	}{
		{"mapped", fmt.Errorf("lookup: %w", apperrors.New(apperrors.NotFound, "missing")), 404},
		{"unmapped application error", apperrors.New(apperrors.Invalid, "bad input"), 500},
		{"unknown kind", apperrors.New(apperrors.Kind(255), "unknown"), 500},
		{"ordinary error", errors.New("storage failed"), 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			WriteError(w, tc.err, apperrors.NotFound)
			require.Equal(t, tc.status, w.Code)
			require.JSONEq(t, `{"error":"`+tc.err.Error()+`"}`, w.Body.String())
		})
	}
}

func TestWriteJSONPreservesResponseShape(t *testing.T) {
	w := httptest.NewRecorder()
	WriteJSON(w, 201, map[string]any{"empty": []string{}, "nil": []string(nil), "text": "quote: \"\n"})
	require.Equal(t, 201, w.Code)
	require.Equal(t, "application/json", w.Header().Get("Content-Type"))
	require.JSONEq(t, `{"empty":[],"nil":null,"text":"quote: \"\n"}`, w.Body.String())
}
