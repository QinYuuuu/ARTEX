package explorationruntime

import (
	"context"
	"testing"

	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func TestRuntimeBindingIdentityAndRelease(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stream := NewBroadcaster()
	chat := &fakeChat{ready: true}
	_, err := Bind(nil, ctx, stream, chat)
	require.Error(t, err)
	_, err = Bind(cfg, nil, stream, chat)
	require.Error(t, err)
	release, err := Bind(cfg, ctx, stream, chat)
	require.NoError(t, err)
	t.Cleanup(release)

	copy := *cfg
	first, err := Lookup(&copy)
	require.NoError(t, err)
	require.NoError(t, first.Context.Err())
	require.Same(t, stream, first.Activities)
	require.Same(t, chat, first.Chat)
	_, err = Bind(cfg, ctx, stream, chat)
	require.ErrorContains(t, err, "already registered")
	cancel()
	second, err := Lookup(cfg)
	require.NoError(t, err)
	require.Error(t, first.Context.Err())
	require.Error(t, second.Context.Err())
	release()
	_, err = Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	releaseNew, err := Bind(cfg, t.Context(), stream, chat)
	require.NoError(t, err)
	t.Cleanup(releaseNew)
	release()
	_, err = Lookup(cfg)
	require.NoError(t, err)
}

func TestRuntimeBindingAllowsMissingStream(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name() + "-no-stream"}
	release, err := Bind(cfg, t.Context(), nil, nil)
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
