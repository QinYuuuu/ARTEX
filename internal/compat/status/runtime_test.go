package status

import (
	"testing"

	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func TestBindingLifecycle(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	_, err := Get(cfg)
	require.Error(t, err)
	_, err = Register(cfg, Bindings{})
	require.Error(t, err)
	b := Bindings{ReadyFunc: func() bool { return true }, ResolveTaskFunc: func(id string) (Task, bool) { require.Equal(t, "42", id); return nil, false }}
	release, err := Register(cfg, b)
	require.NoError(t, err)
	t.Cleanup(release)
	runtime, err := Get(cfg)
	require.NoError(t, err)
	require.True(t, runtime.Ready())
	_, found := runtime.ResolveTask("42")
	require.False(t, found)
	_, err = Register(cfg, b)
	require.Error(t, err)
	release()
	_, err = Get(cfg)
	require.Error(t, err)
	releaseNew, err := Register(cfg, b)
	require.NoError(t, err)
	t.Cleanup(releaseNew)
	release() // A stale release cannot remove a newer owner's binding.
	_, err = Get(cfg)
	require.NoError(t, err)
}
