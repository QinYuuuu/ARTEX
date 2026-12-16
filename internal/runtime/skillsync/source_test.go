package skillsync

import (
	"context"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func TestSourceSharesOwnerAndReleaseDoesNotRemoveReplacement(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	owner := &Worker{root: t.TempDir()}
	require.NoError(t, owner.state.publish(dto.SkillSnapshot{Directory: "snapshot-one"}, nil))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	release, err := Bind(cfg, ctx, owner)
	require.NoError(t, err)
	t.Cleanup(release)
	copy := *cfg
	first, err := Get(&copy)
	require.NoError(t, err)
	second, err := Get(cfg)
	require.NoError(t, err)
	require.Same(t, first, second)
	require.False(t, first.Snapshot().Running)
	require.Equal(t, "snapshot-one", first.Snapshot().Current.Directory)
	_, err = Bind(cfg, ctx, &Worker{})
	require.ErrorContains(t, err, "already registered")
	require.NoError(t, owner.state.publish(dto.SkillSnapshot{Directory: "snapshot-two"}, nil))
	status := second.Snapshot()
	require.True(t, second.Available())
	require.Equal(t, "snapshot-two", status.Current.Directory)

	cancel()
	require.ErrorIs(t, second.Begin(dto.SkillGitSource{}), context.Canceled)
	release()
	_, err = Get(cfg)
	require.ErrorContains(t, err, "not initialized")
	releaseNew, err := Bind(cfg, t.Context(), &Worker{root: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(releaseNew)
	release()
	_, err = Get(cfg)
	require.NoError(t, err)
}

func TestMissingSyncKeepsLocalRootAndApplicationsAreIsolated(t *testing.T) {
	first := &config.Config{RuntimeID: t.Name() + "-first", SkillDir: "first"}
	second := &config.Config{RuntimeID: t.Name() + "-second", SkillDir: "second"}
	for _, cfg := range []*config.Config{first, second} {
		release, err := Bind(cfg, t.Context(), nil)
		require.NoError(t, err)
		t.Cleanup(release)
		source, err := Get(cfg)
		require.NoError(t, err)
		require.Equal(t, cfg.SkillDir, source.Directory())
		require.False(t, source.Available())
		require.EqualError(t, source.Begin(dto.SkillGitSource{}), "Skill Git 同步未初始化")
	}
	_, err := Get(nil)
	require.ErrorContains(t, err, "ID is required")
	_, err = Bind(nil, t.Context(), nil)
	require.ErrorContains(t, err, "ID is required")
	_, err = Bind(first, nil, nil)
	require.ErrorContains(t, err, "context is required")
}
