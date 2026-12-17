package exploration

import (
	"testing"

	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func TestRuntimeBindingIdentityAndRelease(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	stream := NewBroadcaster()
	chat := &fakeChat{ready: true}
	_, err := Bind(nil, stream, chat)
	require.Error(t, err)
	_, err = Bind(&config.Config{}, stream, chat)
	require.Error(t, err)
	release, err := Bind(cfg, stream, chat)
	require.NoError(t, err)
	t.Cleanup(release)

	copy := *cfg
	first, err := Lookup(&copy)
	require.NoError(t, err)
	require.Same(t, stream, first.Activities)
	require.Same(t, chat, first.Chat)
	_, err = Bind(cfg, stream, chat)
	require.ErrorContains(t, err, "already registered")
	release()
	_, err = Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	releaseNew, err := Bind(cfg, stream, chat)
	require.NoError(t, err)
	t.Cleanup(releaseNew)
	release()
	_, err = Lookup(cfg)
	require.NoError(t, err)
}

func TestRuntimeBindingAllowsMissingStream(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name() + "-no-stream"}
	release, err := Bind(cfg, nil, nil)
	require.NoError(t, err)
	t.Cleanup(release)
	runtime, err := Lookup(cfg)
	require.NoError(t, err)
	require.Nil(t, runtime.Activities)
	require.Nil(t, runtime.Chat)
}

type fakeChat struct{ ready bool }

func (f *fakeChat) ChatAvailable(string) bool     { return f.ready }
func (f *fakeChat) ChatUnavailableReason() string { return "" }

var _ ChatAvailability = (*fakeChat)(nil)
