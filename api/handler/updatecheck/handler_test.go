package updatecheck

import (
	"net/http/httptest"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/contracts"
	"github.com/stretchr/testify/require"
)

func TestCheckForceAndResponseContract(t *testing.T) {
	for _, tc := range []struct {
		query string
		force bool
	}{
		{"", false}, {"?force=", false}, {"?force=1", true}, {"?force=0", true},
	} {
		t.Run(tc.query, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/api/update/check"+tc.query, nil)
			in := contracts.UpdateCheckInput{Current: "dev", Proxy: "http://proxy.invalid"}
			service := mockcomponent.NewMockRelease(t)
			service.EXPECT().Check(r.Context(), in, tc.force).Return(contracts.UpdateCheckResult{
				Current: "dev", Mode: "binary", Error: "offline",
			}).Once()
			h := &Handler{releases: service}
			w := httptest.NewRecorder()
			h.Check(w, r, in)
			require.Equal(t, 200, w.Code)
			require.Equal(t, "application/json", w.Header().Get("Content-Type"))
			require.JSONEq(t, `{"current":"dev","mode":"binary","os":"","arch":"","has_backup":false,"repo":"","boot_notice":"","rolled_back":false,"error":"offline"}`, w.Body.String())
		})
	}
}

func TestNewUsesSharedReleaseService(t *testing.T) {
	require.Same(t, New().releases, New().releases)
}
