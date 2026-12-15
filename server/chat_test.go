package server

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/chatruntime"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	"github.com/stretchr/testify/require"
)

func startChatForTest(t *testing.T, s *Server, id string, cancel context.CancelCauseFunc) {
	t.Helper()
	require.NoError(t, s.chatTurns.WithLock(func(turns *chatruntime.Locked) error {
		turns.Start(id, cancel)
		return nil
	}))
}

func TestChatRuntimeBindingLifecycle(t *testing.T) {
	require.Nil(t, db.GetDB())
	s := testServer(&Runtime{life: &Lifetime{}})
	t.Cleanup(s.shutdownForTest)
	s.ctx = t.Context()
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	startChatForTest(t, s, "7", nil)
	state, err := chatruntime.Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, &s.chatTurns, state)
	require.True(t, state.Busy("7"))
	execution, err := chatruntime.LookupExecution(cfg)
	require.NoError(t, err)
	require.IsType(t, llmruntime.TaskChatExecution{}, execution)
	chat := execution.(llmruntime.TaskChatExecution)
	require.Same(t, &s.agents, chat.Models)
	require.Same(t, &s.scheduler, chat.Admission)
	require.Same(t, s.scheduler.Runs, chat.Models.Runs)
	require.Nil(t, db.GetDB())
	require.Len(t, s.life.releases, 1)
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
	s.ctx = t.Context()
	s.skillDir = t.TempDir()
	s.configPath = filepath.Join(t.TempDir(), "startup.json")
	s.sideRequestOutputTokens = 2048
	bound, err := s.bindRuntime()
	require.NoError(t, err)
	cfg := s.RuntimeConfig()
	require.Equal(t, *bound, cfg)
	require.Equal(t, s.skillDir, cfg.SkillDir)
	require.Equal(t, s.configPath, cfg.FilePath)
	require.Equal(t, 2048, cfg.SideRequestOutputTokens)
	require.Empty(t, cfg.Database.DSN, "runtime bindings must not retain database credentials")
	require.NotEmpty(t, cfg.RuntimeID)
	cfg.RuntimeID = ""
	cfg.SkillDir = ""
	require.NotEmpty(t, s.RuntimeConfig().RuntimeID)
	require.Equal(t, s.skillDir, s.RuntimeConfig().SkillDir)
	require.Len(t, s.life.releases, 1)
}
