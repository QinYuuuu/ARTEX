package intercept

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func assetRequest(body, id string) *http.Request {
	r := httptest.NewRequest("POST", "/api/asset-intercept/rules", strings.NewReader(body))
	r.SetPathValue("id", id)
	return r
}

func TestAssetRulesResponseContracts(t *testing.T) {
	c := mocks.NewMockAssetIntercept(t)
	h := &Handler{assets: c}
	c.EXPECT().ListRules(mock.Anything).Return([]dto.AssetInterceptRule{}, nil).Once()
	w := httptest.NewRecorder()
	h.ListAssetRules(w, assetRequest("", ""))
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"rules":[]}`, w.Body.String())
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	row := dto.AssetInterceptRule{ID: 8, Kind: "exact_ip", Pattern: "192.0.2.1", Note: "n", Enabled: true, CreatedAt: now, UpdatedAt: now}
	jsonRule := `{"id":8,"enabled":true,"kind":"exact_ip","pattern":"192.0.2.1","note":"n","builtin":false,"created_at":"2026-01-02T03:04:05Z","updated_at":"2026-01-02T03:04:05Z"}`
	c.EXPECT().ListRules(mock.Anything).Return([]dto.AssetInterceptRule{row}, nil).Once()
	w = httptest.NewRecorder()
	h.ListAssetRules(w, assetRequest("", ""))
	require.JSONEq(t, `{"rules":[`+jsonRule+`]}`, w.Body.String())

	// HTTP decodes values as supplied; the Component owns normalization. Unknown
	// immutable fields are ignored, matching the original JSON decoder contract.
	in := dto.AssetInterceptRuleInput{Kind: "exact_ip", Pattern: " 192.0.2.1 ", Note: "n", Enabled: true}
	body := `{"kind":"exact_ip","pattern":" 192.0.2.1 ","note":"n","enabled":true,"id":999,"builtin":true,"action":"allow"}`
	c.EXPECT().Ready(mock.Anything).Return(nil)
	c.EXPECT().CreateRule(mock.Anything, in).Return(row, nil).Once()
	w = httptest.NewRecorder()
	h.CreateAssetRule(w, assetRequest(body, ""))
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, jsonRule, w.Body.String())
	require.Equal(t, "application/json", w.Header().Get("Content-Type"))
	c.EXPECT().UpdateRule(mock.Anything, int64(8), in).Return(row, nil).Once()
	w = httptest.NewRecorder()
	h.UpdateAssetRule(w, assetRequest(body, "8"))
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, jsonRule, w.Body.String())
	c.EXPECT().DeleteRule(mock.Anything, int64(-2)).Return(nil).Once()
	w = httptest.NewRecorder()
	h.DeleteAssetRule(w, assetRequest("", "-2"))
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"deleted":-2}`, w.Body.String())
	c.EXPECT().ToggleRule(mock.Anything, int64(0), false).Return(nil).Once()
	w = httptest.NewRecorder()
	h.ToggleAssetRule(w, assetRequest(`{}`, "0"))
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"ok":true,"enabled":false}`, w.Body.String())
}

func TestAssetRuleProtocolErrorsAndReadinessOrder(t *testing.T) {
	for _, op := range []string{"create", "update", "delete", "toggle"} {
		for _, tc := range []struct {
			name, id, body string
			unavailable    bool
			status         int
			message        string
		}{
			{"unavailable", "bad", "{", true, 503, "管理后台数据源(PostgreSQL)未连接"},
			{"bad-id", "bad", "{", false, 400, "bad rule id"},
			{"overflow", "9223372036854775808", "{}", false, 400, "bad rule id"},
			{"empty-body", "1", "", false, 400, "EOF"},
			{"bad-json", "1", "{", false, 400, "unexpected EOF"},
		} {
			if op == "create" && (tc.name == "bad-id" || tc.name == "overflow") {
				continue
			}
			if op == "delete" && (tc.name == "empty-body" || tc.name == "bad-json") {
				continue
			}
			t.Run(op+"/"+tc.name, func(t *testing.T) {
				c := mocks.NewMockAssetIntercept(t)
				h := &Handler{assets: c}
				var readyErr error
				if tc.unavailable {
					readyErr = apperrors.New(apperrors.Unavailable, tc.message)
				}
				c.EXPECT().Ready(mock.Anything).Return(readyErr).Once()
				f := map[string]http.HandlerFunc{"create": h.CreateAssetRule, "update": h.UpdateAssetRule, "delete": h.DeleteAssetRule, "toggle": h.ToggleAssetRule}[op]
				w := httptest.NewRecorder()
				f(w, assetRequest(tc.body, tc.id))
				require.Equal(t, tc.status, w.Code)
				require.JSONEq(t, `{"error":"`+tc.message+`"}`, w.Body.String())
			})
		}
	}
}

func TestAssetRuleApplicationErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{
		{apperrors.New(apperrors.Invalid, "invalid rule"), 400},
		{sql.ErrNoRows, 500}, {errors.New("db failed"), 500},
		{apperrors.New(apperrors.Unavailable, "offline"), 503},
	} {
		c := mocks.NewMockAssetIntercept(t)
		h := &Handler{assets: c}
		c.EXPECT().Ready(mock.Anything).Return(nil)
		c.EXPECT().ListRules(mock.Anything).Return(nil, tc.err).Once()
		c.EXPECT().CreateRule(mock.Anything, dto.AssetInterceptRuleInput{}).Return(dto.AssetInterceptRule{}, tc.err).Once()
		c.EXPECT().UpdateRule(mock.Anything, int64(1), dto.AssetInterceptRuleInput{}).Return(dto.AssetInterceptRule{}, tc.err).Once()
		c.EXPECT().DeleteRule(mock.Anything, int64(1)).Return(tc.err).Once()
		c.EXPECT().ToggleRule(mock.Anything, int64(1), false).Return(tc.err).Once()
		for _, f := range []http.HandlerFunc{h.ListAssetRules, h.CreateAssetRule, h.UpdateAssetRule, h.DeleteAssetRule, h.ToggleAssetRule} {
			w := httptest.NewRecorder()
			f(w, assetRequest(`{}`, "1"))
			require.Equal(t, tc.status, w.Code)
			require.JSONEq(t, `{"error":"`+tc.err.Error()+`"}`, w.Body.String())
		}
	}
}
