package traffic

import (
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	source "github.com/Autumn-27/artex/traffic"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestRegistrationLifecycleAndState(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	state := dto.TrafficState{Enabled: false, Proxy: "upstream"}
	tr := &source.Traffic{}
	b := Bindings{SourceFunc: func() *source.Traffic { return tr }, StateFunc: func() dto.TrafficState { return state }}
	release, err := Register(cfg, b)
	require.NoError(t, err)
	defer release()
	r, err := Get(cfg)
	require.NoError(t, err)
	require.Same(t, tr, r.Source())
	require.Equal(t, state, r.State())
	state.Enabled = true
	require.True(t, r.State().Enabled)
	_, err = Register(cfg, b)
	require.Error(t, err)
	release()
	_, err = Get(cfg)
	require.Error(t, err)
	replacement, err := Register(cfg, b)
	require.NoError(t, err)
	defer replacement()
	release()
	_, err = Get(cfg)
	require.NoError(t, err)
	_, err = Register(nil, b)
	require.Error(t, err)
	_, err = Register(&config.Config{RuntimeID: "invalid"}, Bindings{})
	require.Error(t, err)
}
