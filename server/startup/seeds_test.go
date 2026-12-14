package startup

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestSeedPromptsUsesAgentStore(t *testing.T) {
	store := mockdb.NewMockAgentStore(t)
	var id int64
	for key, template := range agent.BuiltinPromptSeeds() {
		id++
		store.EXPECT().GetAgentByKey(key).Return(&db.Agent{ID: id}, nil).Once()
		store.EXPECT().SeedPromptIfEmpty(id, template).Return(nil).Once()
	}
	SeedPrompts(store)
}

func TestPromptUpgradeMarksFailedAttemptAndSkipsNextRun(t *testing.T) {
	const flag = "test_prompt_upgrade"
	settings := mockdb.NewMockSettingsStore(t)
	agents := mockdb.NewMockAgentStore(t)
	seeds := toolSeeds{settings: settings, agents: agents}
	settings.EXPECT().GetSetting(flag).Return("", false, nil).Once()
	agents.EXPECT().GetAgentByKey("goals").Return(nil, errors.New("unavailable")).Once()
	settings.EXPECT().SetSetting(flag, "true").Return(nil).Once()
	seeds.reseedPrompt("goals", flag)
	settings.EXPECT().GetSetting(flag).Return("true", true, nil).Once()
	seeds.reseedPrompt("goals", flag)
}

func TestTriggerSeedAndReporterUpgrade(t *testing.T) {
	tests.InitSharedTestDB(t)
	SeedHostTools()
	store := db.NewTriggerStore()
	rows, err := store.ListTriggersFor("reporter")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	original := rows[0]
	require.True(t, original.OnToolCall)
	require.Equal(t, []string{"report_finding"}, original.ToolNames)
	require.Equal(t, reporterToolCallMessage, original.ToolCallMessage)

	// Simulate an installation with both an old default and a user edit.
	original.ToolCallMessage = reporterToolCallMessageV1
	require.NoError(t, store.UpdateTrigger(original))
	edited, err := store.CreateTrigger(&db.AgentTrigger{AgentKey: "reporter", OnToolCall: true,
		ToolNames: original.ToolNames, ToolCallMessage: "edited"})
	require.NoError(t, err)
	require.NoError(t, db.NewSettingsStore().SetSetting("reporter_trigger_evidence_version_v1", "false"))
	SeedHostTools()
	rows, err = db.NewTriggerStore().ListTriggersFor("reporter")
	require.NoError(t, err)
	original.ToolCallMessage = reporterToolCallMessage
	require.Equal(t, []*db.AgentTrigger{original, edited}, rows)
	require.NoError(t, store.DeleteTriggersForAgent("reporter"))
	SeedHostTools()
	rows, err = store.ListTriggersFor("reporter")
	require.NoError(t, err)
	require.Equal(t, []*db.AgentTrigger{}, rows)
}
