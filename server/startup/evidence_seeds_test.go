package startup

import (
	"encoding/json"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
)

func TestWorkflowMigrationStopsOnConcurrentSchemaEdit(t *testing.T) {
	settings := mockdb.NewMockSettingsStore(t)
	tools := mockdb.NewMockToolSeedStore(t)
	seeds := toolSeeds{settings: settings, tools: tools}
	settings.EXPECT().GetSetting("finding_workflow_tools_v3_host_search_description").Return("true", true, nil).Once()
	settings.EXPECT().GetSetting("finding_workflow_tools_v2_reporter").Return("", false, nil).Once()

	row := &db.Tool{System: true, Schema: json.RawMessage(`{"properties":{}}`)}
	tools.EXPECT().GetTool(mock.Anything, "report_finding").Return(row, nil).Once()
	tools.EXPECT().UpdateSystemToolSchemaIfMatch(mock.Anything, "report_finding", row.Schema, mock.Anything).Return(false, nil).Once()
	// A lost compare-and-swap must leave later bindings and the completion flag untouched.
	seeds.seedFindingWorkflowTools()
}
