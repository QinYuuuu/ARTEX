package task

import (
	"sync"
	"testing"

	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func TestArchiveNotificationsFollowApplicationBinding(t *testing.T) {
	registry := &Registry{}
	bind := func(id string) (*config.Config, *ArchiveSignal, func()) {
		cfg := &config.Config{RuntimeID: id}
		release, err := Bind(cfg, registry, nil)
		require.NoError(t, err)
		t.Cleanup(release)
		tasks, signal, err := LookupArchives(cfg)
		require.NoError(t, err)
		require.Same(t, registry, tasks)
		require.Empty(t, signal.Wake())
		return cfg, signal, release
	}
	cfg, first, release := bind(t.Name())
	_, second, _ := bind(t.Name() + "-other")
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(first.NotifyWorker)
	}
	wg.Wait()
	_, again, err := LookupArchives(cfg)
	require.NoError(t, err)
	require.Same(t, first, again)
	require.Len(t, again.Wake(), 1)
	require.Empty(t, second.Wake())
	<-again.Wake()
	first.NotifyWorker()
	require.Len(t, again.Wake(), 1)

	release()
	_, _, err = LookupArchives(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, replacement, _ := bind(cfg.RuntimeID)
	<-first.Wake()
	first.NotifyWorker()
	require.Empty(t, replacement.Wake())
}
