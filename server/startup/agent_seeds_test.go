package startup

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
)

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
