package settings

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestRunOptionsBorrowLiveSettingsBeforeModelRegistration(t *testing.T) {
	require.Equal(t, dto.WebSearchOptions{Backend: "ddgs"}, (&AgentOptions{}).CurrentWebSearch())
	cfg := &config.Config{RuntimeID: t.Name()}
	_, err := NewAgentOptions(cfg)
	require.Error(t, err)
	state := New()
	release, err := Bind(cfg, state)
	require.NoError(t, err)
	t.Cleanup(release)
	first, err := NewAgentOptions(cfg)
	require.NoError(t, err)
	state.Publish(dto.WebSearchUpdate{Enabled: new(true), Backend: new("tavily"), TavilyKey: new("test")})
	second, err := NewAgentOptions(cfg)
	require.NoError(t, err)
	search := dto.WebSearchOptions{Enabled: true, Backend: "tavily", TavilyKey: "test"}
	require.Equal(t, search, first.CurrentWebSearch())
	require.Equal(t, search, second.CurrentWebSearch())

	// Read all role limits and switches from a single row per construction.
	store := mockdb.NewMockAgentStore(t)
	options := &AgentOptions{state: state, agents: store}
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
	require.Equal(t, fallback, (&AgentOptions{state: state}).RoleOptions("worker"))
	require.Equal(t, dto.AgentRunOptions{RunSeconds: 90, WebSearch: search}, read(&db.Agent{RunSecs: 90}, nil))
	require.True(t, first.CurrentWebSearch().Enabled)
	state.Publish(dto.WebSearchUpdate{Enabled: new(false)})
	require.Equal(t, dto.AgentRunOptions{MaxTurns: 6, WebSearch: search}, read(row, nil))
}

func TestRunPromptsReadsCurrentValuesAndPreservesIndependentFallbacks(t *testing.T) {
	require.Empty(t, (&AgentOptions{}).RunPrompts("chat"))
	store := mockdb.NewMockAgentStore(t)
	options := &AgentOptions{agents: store}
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

func TestAgentOptionsReadSwitchesAtInvocation(t *testing.T) {
	store := mockdb.NewMockSettingsStore(t)
	options := &AgentOptions{settings: store}
	for _, tc := range []struct {
		key      string
		fallback bool
		read     func() bool
	}{
		{"constraints_inject_planner", true, options.InjectPlannerConstraints},
		{"constraints_inject_worker", true, options.InjectWorkerConstraints},
		{"agent_traffic_binding", false, options.FindingTrafficBindingEnabled},
		{"noa_compaction", false, options.NoaCompactionEnabled},
	} {
		for _, enabled := range []bool{true, false} {
			store.EXPECT().GetBool(tc.key, tc.fallback).Return(enabled).Once()
			require.Equal(t, enabled, tc.read(), tc.key)
		}
	}
}

func TestAgentOptionsIsolateApplicationsAndRefreshProfile(t *testing.T) {
	first, second := New(), New()
	first.Publish(dto.WebSearchUpdate{Backend: new("deepseek")})
	second.Publish(dto.WebSearchUpdate{Backend: new("ddgs"), Enabled: new(true)})
	profiles := mockdb.NewMockLLMStore(t)
	configure := func(id string, state State) *AgentOptions {
		cfg := &config.Config{RuntimeID: t.Name() + id}
		release, err := Bind(cfg, state)
		require.NoError(t, err)
		t.Cleanup(release)
		options, err := NewAgentOptions(cfg)
		require.NoError(t, err)
		options.profiles = profiles
		return options
	}
	a, b := configure("a", first), configure("b", second)
	for _, model := range []string{"one", "two"} {
		profiles.EXPECT().ActiveProfile().Return(&db.LLMProfile{Model: model}, nil).Once()
		require.Equal(t, dto.WebSearchOptions{Backend: "deepseek", DeepSeekModel: model}, a.CurrentWebSearch())
		require.Equal(t, dto.WebSearchOptions{Backend: "ddgs", Enabled: true}, b.CurrentWebSearch())
	}
}
