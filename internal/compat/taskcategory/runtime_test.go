package taskcategory

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func TestBindingsLifecycle(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	b := Bindings{CommitChangeFunc: func(id int64, commit func() (*dto.TaskCategory, error)) error {
		require.EqualValues(t, 7, id)
		_, err := commit()
		return err
	}}
	for _, invalid := range []*config.Config{nil, {}} {
		_, err := Register(invalid, b)
		require.Error(t, err)
		_, err = Get(invalid)
		require.Error(t, err)
	}
	_, err := Register(cfg, Bindings{})
	require.Error(t, err)
	_, err = Get(cfg)
	require.ErrorContains(t, err, "not initialized")
	release, err := Register(cfg, b)
	require.NoError(t, err)
	t.Cleanup(release)
	copy := *cfg
	runtime, err := Get(&copy)
	require.NoError(t, err)
	err = runtime.CommitChange(7, func() (*dto.TaskCategory, error) { return &dto.TaskCategory{ID: 7}, nil })
	require.NoError(t, err)
	_, err = Register(cfg, b)
	require.ErrorContains(t, err, "already registered")
	release()
	_, err = Get(cfg)
	require.ErrorContains(t, err, "not initialized")
	next, err := Register(cfg, b)
	require.NoError(t, err)
	t.Cleanup(next)
	release()
	_, err = Get(cfg)
	require.NoError(t, err)
}
