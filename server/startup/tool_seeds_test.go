package startup

import (
	"encoding/json"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/mock"
)

func TestToolSchemaRefreshUsesVersionFlag(t *testing.T) {
	const flag = "tool_schema_refresh_v7_list_facts_paging"
	settings := mockdb.NewMockSettingsStore(t)
	tools := mockdb.NewMockToolSeedStore(t)
	item := dto.ToolDefaults{Key: "sample", Description: "sample tool", Schema: json.RawMessage(`{"type":"object"}`)}
	seeds := toolSeeds{settings: settings, tools: tools, defaults: []dto.ToolDefaults{item}}

	settings.EXPECT().GetSetting(flag).Return("", false, nil).Once()
	tools.EXPECT().RefreshToolDefaults(item.Key, item.Description, item.Schema).Return(nil).Once()
	for _, key := range []string{"goal_met", "insert_assets", "list_facts"} {
		tools.EXPECT().RefreshToolDefaults(key, mock.Anything, mock.Anything).Return(nil).Once()
	}
	settings.EXPECT().SetSetting(flag, "true").Return(nil).Once()
	seeds.refreshBuiltinToolSchemas()

	settings.EXPECT().GetSetting(flag).Return("true", true, nil).Once()
	seeds.refreshBuiltinToolSchemas()
}
