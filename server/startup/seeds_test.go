package startup

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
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
