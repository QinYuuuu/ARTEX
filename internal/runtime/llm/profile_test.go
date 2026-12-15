package llm

import (
	"errors"
	"testing"

	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

type profileStore struct {
	healthStore
	db.LLMStore
	profile *db.LLMProfile
	err     error
	reads   int
}

func (s *profileStore) ProfileByID(int64) (*db.LLMProfile, error) {
	s.reads++
	return s.profile, s.err
}

func (s *profileStore) LLMRetryPolicy() db.LLMRetryPolicy { return db.LLMRetryPolicy{} }

func TestProfileAvailabilityPreservesProviderValidation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		profile *db.LLMProfile
		err     error
		want    bool
	}{
		{name: "missing"},
		{name: "read failure", err: errors.New("read failed")},
		{name: "empty key", profile: &db.LLMProfile{ID: 7, Format: "openai"}},
		{name: "invalid proxy", profile: &db.LLMProfile{ID: 7, Format: "openai", APIKey: "test-key", Proxy: "://invalid"}},
		{name: "configured", profile: &db.LLMProfile{ID: 7, Format: "openai", APIKey: "test-key"}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			owner := &Runtime{}
			store := &profileStore{profile: tc.profile, err: tc.err}
			owner.initialize(nil, store, store, store)
			t.Cleanup(owner.Close)
			require.Equal(t, tc.want, owner.ProfileAvailable(7))
		})
	}
}

func TestProfileAvailabilitySharesPublishedProviderCache(t *testing.T) {
	store := &profileStore{profile: &db.LLMProfile{ID: 7, Format: "openai", APIKey: "test-key"}}
	owner := &Runtime{}
	owner.initialize(nil, store, store, store)
	t.Cleanup(owner.Close)
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := Bind(cfg, owner)
	require.NoError(t, err)
	t.Cleanup(release)
	first, err := Lookup(cfg)
	require.NoError(t, err)
	require.True(t, first.ProfileAvailable(7))
	provider, _, ok := owner.ProviderForProfile(7)
	require.True(t, ok)
	reads := store.reads
	second, err := Lookup(&config.Config{RuntimeID: cfg.RuntimeID})
	require.NoError(t, err)
	require.Same(t, first, second)
	require.True(t, second.ProfileAvailable(7))
	again, _, ok := second.ProviderForProfile(7)
	require.True(t, ok)
	require.Same(t, provider, again)
	require.Equal(t, reads, store.reads, "availability checks must reuse cached providers")
	// Edits become visible through the existing invalidation path.
	store.profile.APIKey = ""
	owner.InvalidateProfiles()
	require.False(t, first.ProfileAvailable(7))
	require.False(t, second.ProfileAvailable(7))
	release()
	_, err = Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}
