package startup

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
)

func TestBindingMigrationRetriesOnlyUntilSuccess(t *testing.T) {
	const flag = "goal_met_unbind_default_v1"
	settings := mockdb.NewMockSettingsStore(t)
	tools := mockdb.NewMockToolSeedStore(t)
	seeds := toolSeeds{settings: settings, tools: tools}

	settings.EXPECT().GetSetting(flag).Return("", false, nil).Twice()
	tools.EXPECT().RemoveAgentFromTool("planner", "goal_met").Return(errors.New("write failed")).Once()
	seeds.unbindGoalMetDefault()

	tools.EXPECT().RemoveAgentFromTool("planner", "goal_met").Return(nil).Once()
	settings.EXPECT().SetSetting(flag, "true").Return(nil).Once()
	seeds.unbindGoalMetDefault()

	settings.EXPECT().GetSetting(flag).Return("true", true, nil).Once()
	seeds.unbindGoalMetDefault()
}
