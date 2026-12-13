package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	skillhandler "github.com/Autumn-27/artex/api/handler/skill"
	"github.com/Autumn-27/artex/component/skillsync"
	appconfig "github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/internal/skillsyncruntime"
	"github.com/stretchr/testify/require"
)

func TestSkillSourceSharesServiceUntilLifetimeShutdown(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(configPath, []byte(`{"skill_git_source":{"enabled":false,"url":"https://example.invalid/skills.git"}}`), 0600))
	t.Setenv("ARTEX_CONFIG", configPath)
	root := t.TempDir()
	syncer, err := skillsync.New(&appconfig.Config{SkillDir: root, FilePath: configPath})
	require.NoError(t, err)
	m := &Manager{life: &Lifetime{}}
	s := &Server{m: m, ctx: t.Context(), skillDir: root, skillSync: syncer, engine: NewEngine(m)}
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	for range 2 {
		_, err = skillhandler.New(cfg)
		require.NoError(t, err)
	}
	source, err := skillsyncruntime.Get(cfg)
	require.NoError(t, err)
	require.Equal(t, syncer.Root(), source.Root())
	status, ready := source.Status()
	require.True(t, ready)
	require.Equal(t, syncer.Status(), status)
	require.Nil(t, status.LastAttempt, "constructing handlers must not admit a sync")
	require.True(t, m.life.cron.StartSkillSync(s.ctx, syncer))
	require.False(t, m.life.cron.StartSkillSync(s.ctx, syncer))
	require.NoError(t, m.Close())
	_, err = skillsyncruntime.Get(cfg)
	require.ErrorContains(t, err, "not initialized")
	require.ErrorIs(t, syncer.Start(t.Context()), context.Canceled, "cron must stop the same service exposed to HTTP")
}
