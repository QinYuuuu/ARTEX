package tokens

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestDayParametersAndResponses(t *testing.T) {
	for _, endpoint := range []string{"daily", "usage"} {
		for _, tc := range []struct {
			query string
			days  int
		}{
			{"", -999}, {"?days=invalid", -999}, {"?days=0", 0}, {"?days=-1", -1}, {"?days=7", 7},
		} {
			t.Run(endpoint+tc.query, func(t *testing.T) {
				r := httptest.NewRequest("GET", "/api/tokens/"+endpoint+tc.query, nil)
				service := mockcomponent.NewMockTokens(t)
				h := &Handler{tokens: service}
				w := httptest.NewRecorder()
				days := tc.days
				if endpoint == "daily" {
					if days == -999 {
						days = 30
					}
					service.EXPECT().Daily(r.Context(), days).Return([]dto.DailyTokenBucket{{Day: "2026-01-02", InputTokens: 1, OutputTokens: 2, CacheReadTokens: 3}}, nil).Once()
					h.Daily(w, r)
					require.JSONEq(t, `[{"day":"2026-01-02","input_tokens":1,"output_tokens":2,"cache_read_tokens":3}]`, w.Body.String())
				} else {
					if days == -999 {
						days = 365
					}
					service.EXPECT().Usage(r.Context(), days).Return(dto.UsageReport{ByProfile: []dto.ProfileUsage{}, Daily: []dto.ProfileDayUsage{}}, nil).Once()
					h.Usage(w, r)
					require.JSONEq(t, `{"by_profile":[],"daily":[]}`, w.Body.String())
				}
				require.Equal(t, 200, w.Code)
				require.Equal(t, "application/json", w.Header().Get("Content-Type"))
			})
		}
	}
}

func TestConversationsResponse(t *testing.T) {
	r := httptest.NewRequest("GET", "/api/tokens/conversations", nil)
	service := mockcomponent.NewMockTokens(t)
	service.EXPECT().Conversations(r.Context()).Return([]dto.ConvTokenSummary{{CreatedAt: "2026-01-02 03:04:05+00", InputTokens: 1, OutputTokens: 2, CacheReadTokens: 3, CacheWriteTokens: 4}}, nil).Once()
	w := httptest.NewRecorder()
	(&Handler{tokens: service}).Conversations(w, r)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `[{"llm_profile_id":null,"created_at":"2026-01-02 03:04:05+00","input_tokens":1,"output_tokens":2,"cache_read_tokens":3,"cache_write_tokens":4}]`, w.Body.String())
}

func TestQueryErrors(t *testing.T) {
	for _, endpoint := range []string{"daily", "conversations", "usage"} {
		t.Run(endpoint, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/api/tokens/"+endpoint, nil)
			service := mockcomponent.NewMockTokens(t)
			h := &Handler{tokens: service}
			failure := errors.New("query failed")
			var handle http.HandlerFunc
			switch endpoint {
			case "daily":
				service.EXPECT().Daily(r.Context(), 30).Return(nil, failure).Once()
				handle = h.Daily
			case "conversations":
				service.EXPECT().Conversations(r.Context()).Return(nil, failure).Once()
				handle = h.Conversations
			case "usage":
				service.EXPECT().Usage(r.Context(), 365).Return(dto.UsageReport{}, failure).Once()
				handle = h.Usage
			}
			w := httptest.NewRecorder()
			handle(w, r)
			require.Equal(t, 500, w.Code)
			require.JSONEq(t, `{"error":"query failed"}`, w.Body.String())
		})
	}
}
