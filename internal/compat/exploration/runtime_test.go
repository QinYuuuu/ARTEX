package exploration

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestRuntimeIdentityAndRelease(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	active := "one"
	bindings := Bindings{ResolveTaskFunc: func(id string) (dto.ExplorationTask, bool) {
		if id == "active" || id == "" {
			id = active
		}
		return dto.ExplorationTask{ID: id}, true
	}, SubscribeFunc: func(string) (<-chan db.Activity, func()) { return nil, func() {} }}
	_, err := Register(nil, bindings)
	require.Error(t, err)
	_, err = Register(cfg, Bindings{})
	require.Error(t, err)
	release, err := Register(cfg, bindings)
	require.NoError(t, err)
	t.Cleanup(release)
	copy := *cfg
	first, err := Get(&copy)
	require.NoError(t, err)
	_, err = Register(cfg, bindings)
	require.ErrorContains(t, err, "already registered")
	task, ok := first.ResolveTask("active")
	require.True(t, ok)
	require.Equal(t, "one", task.ID)
	active = "two"
	second, err := Get(cfg)
	require.NoError(t, err)
	task, ok = second.ResolveTask("")
	require.True(t, ok)
	require.Equal(t, "two", task.ID)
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
