package settings

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func TestRuntimeRegistrationAndRelease(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	_, err := Get(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = Register(cfg, Bindings{})
	require.ErrorContains(t, err, "incomplete")
	bindings := Bindings{
		SnapshotFunc:       func() dto.SettingsState { return dto.SettingsState{LLMRecord: true} },
		PublishTrafficFunc: func(bool) {}, PublishRecordingFunc: func(bool) {},
		PublishGlobalProxyFunc: func(string) error { return nil }, PublishSearchFunc: func(dto.WebSearchUpdate) {},
		InvalidateProfilesFunc: func() {}, RebuildFunc: func() error { return nil }, ReconcileConcurrencyFunc: func() {},
	}
	release, err := Register(cfg, bindings)
	require.NoError(t, err)
	t.Cleanup(release)
	_, err = Register(cfg, bindings)
	require.ErrorContains(t, err, "already registered")
	for range 2 {
		runtime, err := Get(cfg)
		require.NoError(t, err)
		require.True(t, runtime.Snapshot().LLMRecord)
	}
	release()
	_, err = Get(cfg)
	require.ErrorContains(t, err, "not initialized")
	releaseNew, err := Register(cfg, bindings)
	require.NoError(t, err)
	t.Cleanup(releaseNew)
	release()
	_, err = Get(cfg)
	require.NoError(t, err)
}
