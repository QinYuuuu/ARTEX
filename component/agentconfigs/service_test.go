package agentconfigs

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestCreateValidationAndBestEffortSeeding(t *testing.T) {
	for _, in := range []dto.AgentCreate{{Key: "UPPER", Name: "name"}, {Key: "ok", Name: " \n "}} {
		s := &service{store: mockdb.NewMockAgentStore(t)}
		_, err := s.Create(t.Context(), in)
		var app *apperrors.Error
		require.ErrorAs(t, err, &app)
		require.Equal(t, apperrors.Invalid, app.Kind)
	}
	store := mockdb.NewMockAgentStore(t)
	store.On("GetAgentByKey", "custom").Return((*db.Agent)(nil), nil).Once()
	store.On("CreateAgent", "custom", "Name", " description ").Return(&db.Agent{ID: 9007199254740993, Key: "custom", Name: "Name"}, nil).Once()
	store.On("SeedPromptIfEmpty", int64(9007199254740993), mock.Anything).Return(errors.New("seed failed")).Once()
	out, err := (&service{store: store}).Create(t.Context(), dto.AgentCreate{Key: " custom ", Name: " Name ", Description: " description "})
	require.NoError(t, err)
	require.Equal(t, "9007199254740993", out.ID)
}

func TestPrepareBuiltinGuards(t *testing.T) {
	store := mockdb.NewMockAgentStore(t)
	store.On("GetAgentByKey", "planner").Return(&db.Agent{ID: 1, Key: "planner", Builtin: true}, nil)
	store.On("GetAgentByKey", "missing").Return((*db.Agent)(nil), nil).Once()
	s := &service{store: store}
	for _, action := range []string{"update", "delete", "create_trigger"} {
		_, err := s.Prepare(t.Context(), "planner", action)
		require.Error(t, err)
	}
	_, err := s.Prepare(t.Context(), "planner", "")
	require.NoError(t, err)
	_, err = s.Prepare(t.Context(), "missing", "")
	require.EqualError(t, err, "agent not found")
}

type observedRuntime struct{ events *[]string }

func (r observedRuntime) InvalidateProfiles() { *r.events = append(*r.events, "profiles") }
func (r observedRuntime) RefreshAgents()      { *r.events = append(*r.events, "agents") }

func TestConfigWriteOrderingAndRuntimePublication(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "later write fails"}[fail], func(t *testing.T) {
			store := mockdb.NewMockAgentStore(t)
			var events []string
			var writeErr error
			if fail {
				writeErr = errors.New("write failed")
			}
			c1 := store.On("SetAgentLLMProfile", "custom", (*int64)(nil)).Return(nil).Once()
			c2 := store.On("SetAgentMaxTurns", "custom", 0).Return(nil).Once().NotBefore(c1)
			c3 := store.On("SetAgentRunSeconds", "custom", 12).Return(writeErr).Once().NotBefore(c2)
			if !fail {
				store.On("SetAgentTriggerBehavior", "custom", "parallel", "all", 5).Return(nil).Once().NotBefore(c3)
			}
			s := &service{store: store, runtime: observedRuntime{&events}}
			err := s.SaveConfig(t.Context(), dto.AgentTarget{Key: "custom", TriggerRunMode: "serial", TriggerMergeMode: "all", TriggerMaxParallel: 5},
				dto.AgentConfigPatch{ProfilePresent: true, MaxTurns: new(-2), RunSeconds: new(12), TriggerRunMode: new("parallel")})
			if fail {
				require.ErrorIs(t, err, writeErr)
				require.Empty(t, events)
			} else {
				require.NoError(t, err)
				require.Equal(t, []string{"profiles", "agents"}, events)
			}
		})
	}
}

func TestConfigRejectsUnusableProfileBeforeWrites(t *testing.T) {
	store := mockdb.NewMockAgentStore(t)
	profiles := mockdb.NewMockLLMStore(t)
	profiles.EXPECT().ProfileByID(int64(9)).Return(&db.LLMProfile{APIKey: " \n "}, nil).Once()
	err := (&service{store: store, profiles: profiles}).SaveConfig(t.Context(), dto.AgentTarget{Key: "custom"}, dto.AgentConfigPatch{ProfilePresent: true, LLMProfileID: new(int64(9)), MaxTurns: new(10)})
	require.EqualError(t, err, "指定的 LLM 配置不存在或无效")
}

func TestConfigAlwaysRefreshesTasksWithoutProfileChange(t *testing.T) {
	store := mockdb.NewMockAgentStore(t)
	var events []string
	s := &service{store: store, runtime: observedRuntime{&events}}
	require.NoError(t, s.SaveConfig(t.Context(), dto.AgentTarget{Key: "custom"}, dto.AgentConfigPatch{}))
	require.Equal(t, []string{"agents"}, events)
}

func TestGetIncludesVisibilityAndProfileChoices(t *testing.T) {
	ctx := t.Context()
	agents := mockdb.NewMockAgentStore(t)
	visibility := mockdb.NewMockVisibilityStore(t)
	profiles := mockdb.NewMockLLMStore(t)
	const id int64 = 7
	agents.EXPECT().GetAgentByKey("custom").Return(&db.Agent{ID: id, Key: "custom"}, nil).Once()
	agents.EXPECT().CurrentPrompt(id).Return("", nil).Once()
	agents.EXPECT().PromptVars(id).Return(nil, nil).Once()
	agents.EXPECT().ListPromptVersions(id).Return(nil, nil).Once()
	visibility.EXPECT().AgentVisible(ctx, id, "mcp").Return([]int64{13}, nil).Once()
	visibility.EXPECT().AgentSkillNames(ctx, id).Return([]string{"demo"}, nil).Once()
	profiles.EXPECT().ListProfiles().Return([]*db.LLMProfile{
		{ID: 9, Name: "local", Model: "test", IsDefault: true},
	}, nil).Once()

	s := &service{store: agents, visibility: visibility, profiles: profiles}
	out, err := s.Get(ctx, "custom")
	require.NoError(t, err)
	require.Equal(t, dto.AgentVisibility{MCP: []int64{13}, Skill: []string{"demo"}}, out.Visibility)
	require.Equal(t, []dto.AgentProfileChoice{{ID: 9, Name: "local", Model: "test", IsDefault: true}}, out.LLMProfiles)
}

func TestGetPreservesBestEffortReadsAndEmptyShapes(t *testing.T) {
	store := mockdb.NewMockAgentStore(t)
	store.On("GetAgentByKey", "custom").Return(&db.Agent{ID: 7, Key: "custom"}, nil).Once()
	err := errors.New("unavailable")
	store.On("CurrentPrompt", int64(7)).Return("", err).Once()
	store.On("PromptVars", int64(7)).Return(nil, err).Once()
	store.On("ListPromptVersions", int64(7)).Return(nil, err).Once()
	visibility := mockdb.NewMockVisibilityStore(t)
	profiles := mockdb.NewMockLLMStore(t)
	visibility.EXPECT().AgentVisible(t.Context(), int64(7), "mcp").Return(nil, err).Once()
	visibility.EXPECT().AgentSkillNames(t.Context(), int64(7)).Return(nil, err).Once()
	profiles.EXPECT().ListProfiles().Return(nil, err).Once()
	s := &service{store: store, visibility: visibility, profiles: profiles}
	out, gotErr := s.Get(t.Context(), "custom")
	require.NoError(t, gotErr)
	require.Nil(t, out.Visibility.MCP)
	require.NotNil(t, out.Visibility.Skill)
	require.NotNil(t, out.Versions)
	require.NotNil(t, out.LLMProfiles)
	require.Len(t, out.Variables, len(globalPromptVars))
	require.Equal(t, "7", out.Agent.ID)
}

func TestDeleteCleanupRemainsBestEffortAndOrdered(t *testing.T) {
	store := mockdb.NewMockAgentStore(t)
	first := store.On("DeleteAgent", "custom").Return(nil).Once()
	second := store.On("RemoveAgentFromToolBindings", "custom").Return(errors.New("tools failed")).Once().NotBefore(first)
	triggers := mockdb.NewMockTriggerStore(t)
	triggers.On("DeleteTriggersForAgent", "custom").Return(errors.New("triggers failed")).Once().NotBefore(second)
	require.NoError(t, (&service{store: store, triggers: triggers}).Delete(t.Context(), dto.AgentTarget{Key: "custom"}))
}

func TestWrapupPreservesSeparateWritesAndOmittedTimeoutBudget(t *testing.T) {
	store := mockdb.NewMockAgentStore(t)
	first := store.On("SetAgentWrapupPrompt", "custom", "new").Return(nil).Once()
	store.On("SetAgentWrapupMaxTurns", "custom", 0).Return(errors.New("budget failed")).Once().NotBefore(first)
	store.On("SetAgentTaskTimeoutWrapup", "custom", "timeout", 8).Return(nil).Once()
	s := &service{store: store}
	require.EqualError(t, s.SaveWrapup(t.Context(), dto.AgentTarget{Key: "custom"}, dto.AgentWrapupInput{Prompt: "new", MaxTurns: new(-1)}), "budget failed")
	require.NoError(t, s.SaveTaskTimeoutWrapup(t.Context(), dto.AgentTarget{Key: "custom", TaskTimeoutWrapupMaxTurns: 8}, dto.AgentWrapupInput{Prompt: "timeout"}))
}

func TestPromptValidationAndPreview(t *testing.T) {
	store := mockdb.NewMockAgentStore(t)
	store.On("PromptVars", int64(7)).Return([]db.PromptVar{{Name: "Goal", Example: "example"}}, nil)
	store.On("SavePrompt", int64(7), "{{.Goal}} {{.Now}}", "note", "ui").Return(3, nil).Once()
	store.On("CurrentPrompt", int64(7)).Return("{{.Goal}}", nil).Once()
	s := &service{store: store}
	a := dto.AgentTarget{ID: 7, Key: "custom"}
	for _, template := range []string{"{{.Unknown}}", "{{if}}"} {
		_, err := s.SavePrompt(t.Context(), a, dto.AgentPromptInput{Template: template})
		require.Error(t, err)
	}
	version, err := s.SavePrompt(t.Context(), a, dto.AgentPromptInput{Template: "{{.Goal}} {{.Now}}", Note: "note"})
	require.NoError(t, err)
	require.Equal(t, 3, version)
	out := s.PreviewPrompt(t.Context(), a, dto.AgentPreviewInput{Sample: map[string]string{"Goal": "sample"}})
	require.Equal(t, dto.AgentPreview{Rendered: "sample"}, out)
	_, err = s.ResetPrompt(t.Context(), a)
	require.EqualError(t, err, "该 agent 无内置默认提示词，无法恢复")
}

func TestTriggerValidationAndReplacementValues(t *testing.T) {
	for _, in := range []dto.AgentTriggerInput{{IntervalSec: -1}, {OnToolCall: true}} {
		_, err := triggerRecord(in)
		require.Error(t, err)
	}
	store := mockdb.NewMockAgentStore(t)
	triggers := mockdb.NewMockTriggerStore(t)
	triggers.On("UpdateTrigger", mock.MatchedBy(func(in *db.AgentTrigger) bool {
		return in.ID == 42 && in.IntervalSec == 0 && in.OnTaskCreate && !in.Enabled && in.ToolNames == nil
	})).Return(nil).Once()
	require.NoError(t, (&service{store: store, triggers: triggers}).UpdateTrigger(t.Context(), 42, dto.AgentTriggerInput{IntervalSec: -1, OnTaskCreate: true}))
}
