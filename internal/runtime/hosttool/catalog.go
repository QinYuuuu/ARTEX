package hosttool

import (
	"encoding/json"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	actool "github.com/Autumn-27/norma/tool"
)

// Defaults builds only metadata. None of the tool closures escape, so startup
// can register the catalog before execution resources are bound.
func Defaults() []dto.ToolDefaults {
	return defaults("auto", Tasks{}.Tools(), Findings{}.Tools(), Skills{}.Tools(), Platform{}.Tools())
}

// RetestDefaults are installed separately and do not appear in the reset catalog.
func RetestDefaults() []dto.ToolDefaults {
	return defaults(db.FindingRetestAgentKey, Retests{}.Tools())
}

func defaults(agentKey string, groups ...[]actool.CoreTool) []dto.ToolDefaults {
	var rows []dto.ToolDefaults
	for _, group := range groups {
		for _, t := range group {
			schema, _ := json.Marshal(t.InputSchema())
			rows = append(rows, dto.ToolDefaults{Key: t.Name(), Description: t.Description(), Schema: schema, Agents: []string{agentKey}})
		}
	}
	return rows
}

func Catalog() []dto.ToolDefaults {
	var defaults []dto.ToolDefaults
	for _, seed := range agent.BuiltinToolSeeds() {
		schema, _ := json.Marshal(seed.Schema)
		defaults = append(defaults, dto.ToolDefaults{Key: seed.Key, Description: seed.Desc, Schema: schema, Agents: seed.Agents})
	}
	return append(defaults, Defaults()...)
}
