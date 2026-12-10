package statistics

import (
	"errors"
	"net/http/httptest"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestCommandsPreserveLenientFiltersAndResponse(t *testing.T) {
	for _, query := range []string{"?task=invalid&page=bad&size=bad&q=read", "?q=read"} {
		t.Run(query, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/api/commands"+query, nil)
			queries := mockcomponent.NewMockStatisticsQuery(t)
			queries.EXPECT().Commands(r.Context(), dto.CommandFilter{Query: "read", Size: 50}).Return(dto.CommandPage{Commands: []dto.CommandRecord{}, Total: 0}, nil).Once()
			w := httptest.NewRecorder()
			(&Handler{queries: queries}).Commands(w, r)
			require.Equal(t, 200, w.Code)
			require.Equal(t, "application/json", w.Header().Get("Content-Type"))
			require.JSONEq(t, `{"commands":[],"total":0}`, w.Body.String())
		})
	}
	r := httptest.NewRequest("GET", "/api/commands?task=-2&page=-1&size=0", nil)
	id := int64(-2)
	queries := mockcomponent.NewMockStatisticsQuery(t)
	queries.EXPECT().Commands(r.Context(), dto.CommandFilter{ExplorationID: &id, Page: -1}).Return(dto.CommandPage{}, errors.New("query failed")).Once()
	w := httptest.NewRecorder()
	(&Handler{queries: queries}).Commands(w, r)
	require.Equal(t, 500, w.Code)
	require.JSONEq(t, `{"error":"query failed"}`, w.Body.String())
}

func TestToolsAndUsageResponseShapes(t *testing.T) {
	queries := mockcomponent.NewMockStatisticsQuery(t)
	h := &Handler{queries: queries}
	r := httptest.NewRequest("GET", "/api/commands/stats?task=42&q=read", nil)
	id := int64(42)
	queries.EXPECT().Tools(r.Context(), dto.CommandFilter{ExplorationID: &id, Query: "read", Size: 50}).Return([]dto.ToolStat{}, nil).Once()
	w := httptest.NewRecorder()
	h.Tools(w, r)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"stats":[]}`, w.Body.String())

	for _, tc := range []struct {
		query string
		days  int
	}{{"", 365}, {"?days=invalid", 365}, {"?days=0", 0}, {"?days=7", 7}} {
		r := httptest.NewRequest("GET", "/api/tokens/usage"+tc.query, nil)
		queries.EXPECT().Usage(r.Context(), tc.days).Return(dto.UsageReport{ByProfile: []dto.ProfileUsage{}, Daily: []dto.ProfileDayUsage{}}, nil).Once()
		w := httptest.NewRecorder()
		h.Usage(w, r)
		require.Equal(t, 200, w.Code)
		require.JSONEq(t, `{"by_profile":[],"daily":[]}`, w.Body.String())
	}
}
