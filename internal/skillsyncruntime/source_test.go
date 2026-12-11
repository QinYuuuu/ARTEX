package skillsyncruntime

import (
	"context"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

type sourceFixture struct {
	state State
	ctx   context.Context
}

func (s *sourceFixture) Root() string                    { return s.state.Snapshot().Current.Directory }
func (s *sourceFixture) Status() dto.SkillSyncStatus     { return s.state.Snapshot() }
func (s *sourceFixture) Start(ctx context.Context) error { s.ctx = ctx; return ctx.Err() }

func TestSourceSharesOwnerAndReleaseDoesNotRemoveReplacement(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	owner := &sourceFixture{}
	require.NoError(t, owner.state.Publish(dto.SkillSnapshot{Directory: "snapshot-one"}, nil))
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
	require.Nil(t, owner.ctx, "lookup must not start background work")
	require.Equal(t, "snapshot-one", first.Root())
	_, err = Bind(cfg, ctx, &sourceFixture{})
	require.ErrorContains(t, err, "already registered")
	require.NoError(t, owner.state.Publish(dto.SkillSnapshot{Directory: "snapshot-two"}, nil))
	status, ok := second.Status()
	require.True(t, ok)
	require.Equal(t, "snapshot-two", status.Current.Directory)
	require.NoError(t, first.Start())
	require.Equal(t, ctx, owner.ctx)
	cancel()
	require.ErrorIs(t, second.Start(), context.Canceled)
	release()
	_, err = Get(cfg)
	require.ErrorContains(t, err, "not initialized")
	releaseNew, err := Bind(cfg, t.Context(), owner)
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
		require.Equal(t, cfg.SkillDir, source.Root())
		_, ok := source.Status()
		require.False(t, ok)
		require.EqualError(t, source.Start(), "Skill Git 同步未初始化")
	}
	_, err := Get(nil)
	require.ErrorContains(t, err, "ID is required")
	_, err = Bind(nil, t.Context(), nil)
	require.ErrorContains(t, err, "ID is required")
	_, err = Bind(first, nil, nil)
	require.ErrorContains(t, err, "context is required")
}
