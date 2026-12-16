package agentoptions

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component/settings"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
	"github.com/stretchr/testify/require"
)

func TestRunOptionsBorrowLiveSettingsBeforeModelRegistration(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	_, err := New(cfg)
	require.Error(t, err)
	state := mockruntime.NewMockSettingsState(t)
	var snapshot dto.WebSearchState
	state.EXPECT().Snapshot().RunAndReturn(func() dto.WebSearchState { return snapshot })
	release, err := settingsruntime.Bind(cfg, state)
	require.NoError(t, err)
	t.Cleanup(release)
	first, err := New(cfg)
	require.NoError(t, err)
	snapshot = dto.WebSearchState{WebSearchEnabled: true, WebSearchBackend: "tavily", TavilyKey: "test"}
	second, err := New(cfg)
	require.NoError(t, err)
	search := dto.WebSearchOptions{Enabled: true, Backend: "tavily", TavilyKey: "test"}
	require.Equal(t, search, first.CurrentWebSearch())
	require.Equal(t, search, second.CurrentWebSearch())

	// Read all role limits and switches from a single row per construction.
	store := mockdb.NewMockAgentStore(t)
	reader, err := settings.NewReader(cfg)
	require.NoError(t, err)
	options := &runOptions{Reader: reader, store: store}
	read := func(row *db.Agent, err error) dto.AgentRunOptions {
		t.Helper()
		store.EXPECT().GetAgentByKey("worker").Return(row, err).Once()
		return options.RoleOptions("worker")
	}
	row := &db.Agent{MaxTurns: 6, WebSearch: true}
	require.Equal(t, dto.AgentRunOptions{MaxTurns: 6, RunSeconds: 0, WebSearch: search}, read(row, nil))
	search.Enabled = false
	fallback := dto.AgentRunOptions{RunSeconds: 1200, WebSearch: search}
	require.Equal(t, fallback, read(nil, nil))
	require.Equal(t, fallback, read(nil, errors.New("unavailable")))
	require.Equal(t, fallback, (&runOptions{Reader: reader}).RoleOptions("worker"))
	require.Equal(t, dto.AgentRunOptions{RunSeconds: 90, WebSearch: search}, read(&db.Agent{RunSecs: 90}, nil))
	require.True(t, first.CurrentWebSearch().Enabled)
	snapshot.WebSearchEnabled = false
	require.Equal(t, dto.AgentRunOptions{MaxTurns: 6, WebSearch: search}, read(row, nil))
}

func TestRunPromptsReadsCurrentValuesAndPreservesIndependentFallbacks(t *testing.T) {
	require.Empty(t, (&runOptions{}).RunPrompts("chat"))
	store := mockdb.NewMockAgentStore(t)
	options := &runOptions{store: store}
	store.EXPECT().GetAgentByKey("chat").Return(nil, nil).Once()
	store.EXPECT().GetAgentByKey("chat").Return(nil, errors.New("read failed")).Once()
	require.Empty(t, options.RunPrompts("chat"))
	require.Empty(t, options.RunPrompts("chat"))

	row := &db.Agent{ID: 19, WrapupPrompt: "summary", WrapupMaxTurns: 3,
		TaskTimeoutWrapupPrompt: "deadline", TaskTimeoutWrapupMaxTurns: 4}
	store.EXPECT().GetAgentByKey("chat").Return(row, nil).Twice()
	store.EXPECT().CurrentPrompt(row.ID).Return("unreadable", errors.New("template unavailable")).Once()
	store.EXPECT().CurrentPrompt(row.ID).Return("edited", nil).Once()
	first := options.RunPrompts("chat")
	require.Equal(t, dto.AgentPrompts{WrapupPrompt: "summary", WrapupMaxTurns: 3, TaskTimeoutWrapupPrompt: "deadline", TaskTimeoutWrapupMaxTurns: 4}, first)
	row.WrapupMaxTurns = 6
	second := options.RunPrompts("chat")
	require.Equal(t, "edited", second.System)
	require.Equal(t, 6, second.WrapupMaxTurns)
	require.Equal(t, 3, first.WrapupMaxTurns)
}
