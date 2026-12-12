package llm

import (
	"errors"
	"fmt"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestPoolSettingsPreservedWhenProfilesUnavailable(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		for _, fallback := range []bool{false, true} {
			for _, listErr := range []error{nil, errors.New("profiles unavailable")} {
				t.Run(fmt.Sprintf("enabled=%t/fallback=%t/list-error=%t", enabled, fallback, listErr != nil), func(t *testing.T) {
					s, store, _, _ := fixture(t)
					s.runtime = nil // Status queries no longer use Server callbacks.
					settings := mockdb.NewMockSettingsStore(t)
					settings.EXPECT().GetBool("llm_pool_enabled", false).Return(enabled).Once()
					settings.EXPECT().GetBool("llm_pool_bind_fallback", false).Return(fallback).Once()
					s.settings = settings
					store.EXPECT().ListProfiles().Return([]*db.LLMProfile(nil), listErr).Once()

					out, err := s.Pool(t.Context())
					require.NoError(t, err)
					require.Equal(t, dto.LLMPoolStatus{
						Enabled: enabled, BindFallback: fallback, Chain: []dto.LLMPoolMemberStatus{},
					}, out)
				})
			}
		}
	}
}

func TestPoolReadsUpdatedSettings(t *testing.T) {
	s, store, _, _ := fixture(t)
	s.runtime = nil
	settings := mockdb.NewMockSettingsStore(t)
	settings.EXPECT().GetBool("llm_pool_enabled", false).Return(false).Once()
	settings.EXPECT().GetBool("llm_pool_bind_fallback", false).Return(false).Once()
	settings.EXPECT().GetBool("llm_pool_enabled", false).Return(true).Once()
	settings.EXPECT().GetBool("llm_pool_bind_fallback", false).Return(true).Once()
	s.settings = settings
	store.EXPECT().ListProfiles().Return([]*db.LLMProfile(nil), nil).Twice()

	before, err := s.Pool(t.Context())
	require.NoError(t, err)
	require.False(t, before.Enabled)
	require.False(t, before.BindFallback)
	after, err := s.ResetPool(t.Context(), 7)
	require.NoError(t, err)
	require.True(t, after.Enabled)
	require.True(t, after.BindFallback)
}

// The status list drives the "轮询顺序" strip in the UI, so it has to match the
// order PoolProfiles actually runs: active first, then priority DESC, then id ASC
// (input arrives id-ordered, so equal priorities must keep their relative order).
func TestSortPoolStatusMatchesChainOrder(t *testing.T) {
	in := []dto.LLMPoolMemberStatus{
		{ProfileID: "1", Name: "low", Priority: 0},
		{ProfileID: "2", Name: "active", Priority: 0, Active: true},
		{ProfileID: "3", Name: "high", Priority: 10},
		{ProfileID: "4", Name: "mid-a", Priority: 5},
		{ProfileID: "5", Name: "mid-b", Priority: 5},
	}
	sortPoolStatus(in)

	want := []string{"active", "high", "mid-a", "mid-b", "low"}
	for i, w := range want {
		if in[i].Name != w {
			got := make([]string, len(in))
			for j, m := range in {
				got[j] = m.Name
			}
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
}

// The active profile heads the chain no matter how low its own priority is —
// that's the documented precedence, and the UI must not imply otherwise.
func TestActiveProfileHeadsStatusList(t *testing.T) {
	in := []dto.LLMPoolMemberStatus{
		{ProfileID: "1", Name: "loud", Priority: 999},
		{ProfileID: "2", Name: "active", Priority: -5, Active: true},
	}
	sortPoolStatus(in)
	if in[0].Name != "active" {
		t.Fatalf("head = %q, want the active profile regardless of priority", in[0].Name)
	}
}
