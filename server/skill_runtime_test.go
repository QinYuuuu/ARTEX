package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/agent"
	skillhandler "github.com/Autumn-27/artex/api/handler/skill"
	"github.com/Autumn-27/artex/component/skillsync"
	appconfig "github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/skillsyncruntime"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/stretchr/testify/require"
)

func TestSkillSourceSharesServiceUntilLifetimeShutdown(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(configPath, []byte(`{"skill_git_source":{"enabled":false,"url":"https://example.invalid/skills.git"}}`), 0600))
	t.Setenv("ARTEX_CONFIG", configPath)
	root := t.TempDir()
	syncer, err := skillsync.New(&appconfig.Config{SkillDir: root, FilePath: configPath})
	require.NoError(t, err)
	s := testServer(&Runtime{life: &Lifetime{}})
	s.ctx = t.Context()
	s.skillDir = root
	s.skillSync = syncer
	s.engine = s.buildEngine()
	t.Cleanup(s.shutdownForTest)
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
	require.True(t, s.life.cron.StartSkillSync(s.ctx, syncer))
	require.False(t, s.life.cron.StartSkillSync(s.ctx, syncer))
	s.shutdownForTest()
	_, err = skillsyncruntime.Get(cfg)
	require.ErrorContains(t, err, "not initialized")
	require.ErrorIs(t, syncer.Start(t.Context()), context.Canceled, "cron must stop the same service exposed to HTTP")
}

func TestMeterSkillUsage(t *testing.T) {
	store := mockdb.NewMockUsageStore(t)
	store.EXPECT().InsertSkillUsage(&db.SkillUsage{
		Skill: "missing", AgentKey: "demo", TaskID: 12, ExplorationID: 3, IntentID: 4,
		SessionID: "session", ArgsLen: 5, Found: false,
	}).Return(errors.New("ledger unavailable")).Once()

	calls := 0
	base := actool.Build(actool.Spec{
		Name: "demo",
		Run: func(context.Context, json.RawMessage, *actool.ToolContext) (actool.Result, error) {
			calls++
			return actool.Result{}, nil
		},
	})
	ri := agent.RunInfo{TaskID: 12, ExplorationID: 3, IntentID: 4, SessionID: "session"}
	require.Same(t, base, meterSkillTool(base, nil, nil, "demo", ri))
	require.Same(t, base, meterTool(base, nil, "demo", "demo", ri))
	wrapped := meterSkillTool(base, store, nil, "demo", ri)
	for _, raw := range []string{`{"name":" missing ","args":"hello"}`, `{"name":" "}`, `{`} {
		_, err := wrapped.Call(t.Context(), json.RawMessage(raw), nil)
		require.NoError(t, err)
	}
	require.Equal(t, 3, calls)
}
