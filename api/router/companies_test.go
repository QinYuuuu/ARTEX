package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Autumn-27/artex/api/handler/company"
	"github.com/Autumn-27/artex/config"
	legacy "github.com/Autumn-27/artex/internal/compat/company"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	"github.com/stretchr/testify/require"
)

func TestCompanyRoutesWithoutDatabase(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := legacydb.Register(cfg, nil)
	require.NoError(t, err)
	t.Cleanup(release)
	release, err = legacy.Register(cfg, legacy.Bindings{CommitDeletionFunc: func(int64, func() (int64, error)) (int64, error) {
		t.Fatal("unavailable database must not mutate runtime")
		return 0, nil
	}})
	require.NoError(t, err)
	t.Cleanup(release)
	for range 2 {
		h, err := company.New(cfg)
		require.NoError(t, err)
		mux := http.NewServeMux()
		registerCompanyRoutes(mux, h)
		for _, tc := range []struct{ method, path string }{
			{"GET", "/api/companies"}, {"POST", "/api/companies"}, {"GET", "/api/companies/bad"},
			{"DELETE", "/api/companies/7"}, {"POST", "/api/companies/7/scope"}, {"POST", "/api/companies/reattribute"},
		} {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
			require.Equal(t, 503, w.Code, tc.path)
			require.JSONEq(t, `{"error":"database unavailable"}`, w.Body.String())
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("PATCH", "/api/companies", nil))
		require.Equal(t, 405, w.Code)
	}
}
