package server

import (
	"path/filepath"
	"testing"

	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/chatruntime"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	"github.com/stretchr/testify/require"
)

func TestChatRuntimeBindingLifecycle(t *testing.T) {
	require.Nil(t, db.GetDB())
	s := testServer(&Runtime{life: &Lifetime{}})
	cfg := s.bindForTest(t)

	state, err := chatruntime.Lookup(cfg)
	require.NoError(t, err)
	require.NoError(t, state.WithLock(func(turns *chatruntime.Locked) error {
		turns.Start("7", nil)
		return nil
	}))
	again, err := chatruntime.Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, state, again)
	require.True(t, state.Busy("7"))
	execution, err := chatruntime.LookupExecution(cfg)
	require.NoError(t, err)
	require.IsType(t, llmruntime.TaskChatExecution{}, execution)
	chat := execution.(llmruntime.TaskChatExecution)
	require.Same(t, s.models, chat.Models.Runtime)
	require.Same(t, s.scheduler, chat.Admission)
	require.Same(t, s.scheduler.Runs, chat.Models.Runs)
	require.Nil(t, db.GetDB())
	require.NotEmpty(t, s.life.bindings)
	s.shutdownForTest()
	_, err = chatruntime.LookupExecution(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = chatruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}

func TestRuntimeConfigReturnsIndependentStartupSnapshot(t *testing.T) {
	t.Setenv("ARTEX_BTW_MAX_OUTPUT_TOKENS", "8192")
	t.Setenv("ARTEX_SKILL_DIR", "changed-environment")
	s := testServer(&Runtime{life: &Lifetime{}})
	t.Cleanup(s.shutdownForTest)
	input := &config.Config{
		DataDir: t.TempDir(), SkillDir: t.TempDir(), FilePath: filepath.Join(t.TempDir(), "startup.json"),
		SideRequestOutputTokens: 2048,
	}
	input.Database.DSN = "private"
	require.NoError(t, s.initForTest(input))
	require.NoError(t, (&runtimeBindings{ctx: t.Context()}).bind(s))
	bound := s.runtimeConfig
	cfg := s.RuntimeConfig()
	require.Equal(t, *bound, cfg)
	require.Equal(t, input.SkillDir, cfg.SkillDir)
	require.Equal(t, input.FilePath, cfg.FilePath)
	require.Equal(t, 2048, cfg.SideRequestOutputTokens)
	require.Empty(t, cfg.Database.DSN, "runtime bindings must not retain database credentials")
	require.NotEmpty(t, cfg.RuntimeID)
	cfg.RuntimeID = ""
	cfg.SkillDir = ""
	require.NotEmpty(t, s.RuntimeConfig().RuntimeID)
	require.Equal(t, input.SkillDir, s.RuntimeConfig().SkillDir)
	require.NotEmpty(t, s.life.bindings)
}
