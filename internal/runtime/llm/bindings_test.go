package llm

import (
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

type healthStore struct {
	db.ModelRuntimeStore
	db.SettingsStore
	rows    []db.LLMHealth
	mu      sync.Mutex
	cleared []int64
}

func (s *healthStore) GetBool(_ string, fallback bool) bool   { return fallback }
func (s *healthStore) LoadLLMHealth() ([]db.LLMHealth, error) { return s.rows, nil }
func (s *healthStore) ClearLLMHealth(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleared = append(s.cleared, id)
	return nil
}

func TestBindingsShareHealthAndKeepOwnerLifecycle(t *testing.T) {
	until := time.Now().Add(time.Hour)
	store := &healthStore{rows: []db.LLMHealth{
		{ProfileID: 7, Fails: 2, LastError: "temporary failure"},
		{ProfileID: 8, Trips: 1, OpenUntil: &until},
	}}
	owner := &Runtime{}
	owner.initialize(nil, store, nil, store)
	t.Cleanup(owner.Close)
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := Bind(cfg, owner)
	require.NoError(t, err)
	t.Cleanup(release)
	first, err := Lookup(cfg)
	require.NoError(t, err)
	second, err := Lookup(&config.Config{RuntimeID: cfg.RuntimeID})
	require.NoError(t, err)
	require.Same(t, owner, first.(*binding).Runtime)
	require.ErrorIs(t, first.Apply(dto.ModelConfig{}, ""), errAgentEnvironment)
	require.False(t, first.Ready())
	require.Same(t, first, second)
	snapshot := first.HealthSnapshot()
	require.Equal(t, 2, snapshot[7].Fails)
	require.Equal(t, "temporary failure", snapshot[7].LastError)
	require.Equal(t, until, snapshot[8].OpenUntil)
	delete(snapshot, 8)
	require.Contains(t, second.HealthSnapshot(), int64(8))
	first.ResetHealth(7)
	require.NotContains(t, second.HealthSnapshot(), int64(7))
	require.Contains(t, second.HealthSnapshot(), int64(8))

	release()
	_, err = Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	// Releasing access must neither reset health nor close persistence jobs.
	owner.ResetHealth(8)
	owner.Close()
	require.ElementsMatch(t, []int64{7, 8}, store.cleared)
}

func TestBindingIsolationValidationAndStaleRelease(t *testing.T) {
	owner := &Runtime{}
	owner.initialize(nil, nil, nil, nil)
	t.Cleanup(owner.Close)
	cfg := &config.Config{RuntimeID: t.Name()}
	for _, invalid := range []*config.Config{nil, {}} {
		_, err := Bind(invalid, owner)
		require.ErrorContains(t, err, "ID is required")
		_, err = Lookup(invalid)
		require.ErrorContains(t, err, "ID is required")
	}
	for _, invalid := range []*Runtime{nil, {}} {
		_, err := Bind(cfg, invalid)
		require.ErrorContains(t, err, "not initialized")
	}
	release, err := Bind(cfg, owner)
	require.NoError(t, err)
	t.Cleanup(release)
	_, err = Bind(cfg, owner)
	require.ErrorContains(t, err, "already registered")
	_, err = Lookup(&config.Config{RuntimeID: t.Name() + "/other"})
	require.ErrorContains(t, err, "not initialized")
	release()
	replacement, err := Bind(cfg, owner)
	require.NoError(t, err)
	t.Cleanup(replacement)
	release()
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			runtime, err := Lookup(cfg)
			require.NoError(t, err)
			require.Same(t, owner, runtime.(*binding).Runtime)
			runtime.ResetHealth(7)
		})
	}
	wg.Wait()
}
