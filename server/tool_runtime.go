package server

import (
	"context"
	"encoding/json"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	legacy "github.com/Autumn-27/artex/internal/compat/tool"
	actool "github.com/Autumn-27/norma/tool"
)

func (s *Server) toolRuntime() legacy.Bindings {
	return legacy.Bindings{DefaultsFunc: s.toolDefaults, TestFunc: s.testTool}
}

func (s *Server) toolDefaults(key string) (dto.ToolDefaults, bool) {
	for _, seed := range agent.BuiltinToolSeeds() {
		if seed.Key != key {
			continue
		}
		schema, _ := json.Marshal(seed.Schema)
		return dto.ToolDefaults{Key: seed.Key, Description: seed.Desc, Schema: schema, Agents: seed.Agents}, true
	}
	for _, tool := range append(s.orchestrationTools(), s.platformTools()...) {
		if tool.Name() != key {
			continue
		}
		schema, _ := json.Marshal(tool.InputSchema())
		return dto.ToolDefaults{Key: tool.Name(), Description: tool.Description(), Schema: schema, Agents: []string{"auto"}}, true
	}
	return dto.ToolDefaults{}, false
}

func (s *Server) testTool(ctx context.Context, in dto.ToolTestInput) dto.ToolTestResult {
	tc := &actool.ToolContext{WorkingDir: s.m.dir}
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
