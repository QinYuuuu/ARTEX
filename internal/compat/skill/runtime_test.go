package skill

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func TestBindingsIdentityAndRelease(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	b := Bindings{RootFunc: func() string { return "snapshot" }, StatusFunc: func() (dto.SkillSyncStatus, bool) { return dto.SkillSyncStatus{Managed: true}, true }, StartFunc: func() error { return nil }}
	release, err := Register(cfg, b)
	require.NoError(t, err)
	t.Cleanup(release)
	copy := *cfg
	first, err := Get(&copy)
	require.NoError(t, err)
	require.Equal(t, "snapshot", first.Root())
	_, err = Register(cfg, b)
	require.ErrorContains(t, err, "already registered")
	release()
	_, err = Get(cfg)
	require.ErrorContains(t, err, "not initialized")
	releaseNew, err := Register(cfg, b)
	require.NoError(t, err)
	t.Cleanup(releaseNew)
	release()
	_, err = Get(cfg)
	require.NoError(t, err)
}
