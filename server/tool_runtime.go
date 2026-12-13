package server

import (
	"context"
	"encoding/json"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/internal/trafficruntime"
	actool "github.com/Autumn-27/norma/tool"
)

// Only metadata survives startup. The host tools themselves capture the Orchestrator.
func (s *Orchestrator) toolCatalog() []dto.ToolDefaults {
	var defaults []dto.ToolDefaults
	for _, seed := range agent.BuiltinToolSeeds() {
		schema, _ := json.Marshal(seed.Schema)
		defaults = append(defaults, dto.ToolDefaults{Key: seed.Key, Description: seed.Desc, Schema: schema, Agents: seed.Agents})
	}
	for _, tool := range append(s.orchestrationTools(), s.platformTools()...) {
		schema, _ := json.Marshal(tool.InputSchema())
		defaults = append(defaults, dto.ToolDefaults{Key: tool.Name(), Description: tool.Description(), Schema: schema, Agents: []string{"auto"}})
	}
	return defaults
}

type customToolRunner struct {
	dir   string
	proxy trafficruntime.AgentProxy
}

func (s *Orchestrator) customToolRunner() customToolRunner {
	return customToolRunner{dir: s.dir, proxy: s.agentProxy()}
}

func (s customToolRunner) Test(ctx context.Context, in dto.ToolTestInput) dto.ToolTestResult {
	tc := &actool.ToolContext{WorkingDir: s.dir}
	var result actool.Result
	switch in.Kind {
	case "command":
		result, _ = s.runCommandTool(ctx, in.Exec, in.Params, tc)
	case "script":
		result, _ = s.runScriptTool(ctx, "test", in.Exec, in.Params, tc)
	case "http":
		result, _ = s.runHTTPTool(ctx, in.Exec, in.Params, tc)
	}
	return dto.ToolTestResult{Output: result.Flatten(), IsError: result.IsError}
}
