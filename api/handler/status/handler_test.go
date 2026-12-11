package status

import (
	"errors"
	"net/http/httptest"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/require"
)

func TestHealth(t *testing.T) {
	r := httptest.NewRequest("GET", "/api/health", nil)
	service := mockcomponent.NewMockStatus(t)
	service.EXPECT().Health(r.Context()).Return(dto.Health{OK: true, Service: "artex", Version: "v1.2.3"}).Once()
	w := httptest.NewRecorder()
	(&Handler{status: service}).Health(w, r)
	require.Equal(t, 200, w.Code)
	require.Equal(t, "application/json", w.Header().Get("Content-Type"))
	require.JSONEq(t, `{"ok":true,"service":"artex","version":"v1.2.3"}`, w.Body.String())
}

func TestStatsQuery(t *testing.T) {
	for _, task := range []string{"", "active", "42", "0042"} {
		t.Run(task, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/api/stats?task="+task, nil)
			service := mockcomponent.NewMockStatus(t)
			service.EXPECT().Stats(r.Context(), task).Return(dto.StatusStats{EngineMode: "idle"}, nil).Once()
			w := httptest.NewRecorder()
			(&Handler{status: service}).Stats(w, r)
			require.Equal(t, 200, w.Code)
			require.Equal(t, "application/json", w.Header().Get("Content-Type"))
			require.JSONEq(t, `{"engine_mode":"idle","llm_configured":false}`, w.Body.String())
		})
	}
}

func TestStatsErrors(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code int
	}{
		{apperrors.New(apperrors.NotFound, "task not found"), 404},
		{apperrors.New(apperrors.Invalid, "unexpected application error"), 500},
		{errors.New("query failed"), 500},
	} {
		t.Run(tc.err.Error(), func(t *testing.T) {
			r := httptest.NewRequest("GET", "/api/stats?task=missing", nil)
			service := mockcomponent.NewMockStatus(t)
			service.EXPECT().Stats(r.Context(), "missing").Return(dto.StatusStats{}, tc.err).Once()
			w := httptest.NewRecorder()
			(&Handler{status: service}).Stats(w, r)
			require.Equal(t, tc.code, w.Code)
			require.JSONEq(t, `{"error":"`+tc.err.Error()+`"}`, w.Body.String())
		})
	}
}
