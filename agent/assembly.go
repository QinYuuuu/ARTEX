package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"runtime/debug"
	"slices"

	"github.com/Autumn-27/artex/common/dto"
	actool "github.com/Autumn-27/norma/tool"
)

// DeferredInfo carries the deferred-tools wiring an agent needs to build its
// Options: the MCP tool names whose schemas are withheld, the subset listed in the
// global system-prompt block (non-skill-gated), and the shared session unlock set.
// UnlockSkill unlocks a named skill's MCPs — hosts call it to rebuild the unlock set
// from history on a resumed session (design doc C2).
type DeferredInfo struct {
	FindingGuidance string            // derived from the final permitted tools, including DB overrides
	Deferred        []string          // all MCP tool names (schema withheld)
	GlobalNames     []string          // MCP names to list in the system-prompt block
	Unlock          *actool.UnlockSet // shared call-gate; nil when no MCP tools
	UnlockSkill     func(skillName string)
}

// ToolAssembler supplies the host's tools and applies the catalog for one run.
// Implementations must support concurrent runs and keep session state local.
type ToolAssembler interface {
	Augment(ctx context.Context, agentKey string) ([]actool.CoreTool, DeferredInfo, func())
	Resolve(ctx context.Context, agentKey string, tools []actool.CoreTool) []actool.CoreTool
}

// AgentOptions provides global settings, role limits and per-run prompts.
type AgentOptions interface {
	CurrentWebSearch() dto.WebSearchOptions
	NoaCompactionEnabled() bool
	FindingTrafficBindingEnabled() bool
	InjectPlannerConstraints() bool
	InjectWorkerConstraints() bool
	RunPrompts(key string) dto.AgentPrompts
	RoleOptions(key string) dto.AgentRunOptions
}

// Cached agents receive these dependencies before publication. Configuration
// values and tool sessions are resolved separately for each invocation.
type agentConfig struct {
	options   AgentOptions
	assembler ToolAssembler
}

func (a *agentConfig) SetAgentOptions(options AgentOptions) {
	a.options = options
}

func (a *agentConfig) SetToolAssembler(assembler ToolAssembler) {
	a.assembler = assembler
}

func (a agentConfig) newToolSet(ts *Blackboard, worker string) *ToolSet {
	tools := NewToolSet(ts, worker)
	tools.SetAgentOptions(a.options)
	return tools
}

// AugmentTools returns the final tools and a per-run cleanup the caller must defer.
func (a agentConfig) AugmentTools(ctx context.Context, agentKey string, base []actool.CoreTool) ([]actool.CoreTool, DeferredInfo, func()) {
	var def DeferredInfo
	cleanup := func() {}
	out := base
	if a.assembler != nil {
		extra, info, closeSession := a.assembler.Augment(ctx, agentKey)
		def = info
		if closeSession != nil {
			cleanup = closeSession
		}
		out = a.assembler.Resolve(ctx, agentKey, slices.Concat(base, extra))
	}
	out, def.FindingGuidance = findingWorkflowTools(agentKey, out, findingTrafficBindingEnabled(a.options))
	for i, t := range out {
		out[i] = guardPanic(t)
	}
	return out, def, cleanup
}

// guardPanic turns a panicking tool handler into an ordinary tool error. The
// harness runs each tool on its own goroutine, so a panic inside a handler can't
// be recovered by the caller that started the run — it takes the whole process
// down, and on restart the agent replays the same call and crashes again. Applied
// last, so it covers every tool the agent can reach: domain, SDK, MCP and skill.
func guardPanic(t actool.CoreTool) actool.CoreTool { return &guardedTool{CoreTool: t} }

type guardedTool struct{ actool.CoreTool }

func (g *guardedTool) Call(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (res actool.Result, err error) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[tools] %s panic: %v\n%s", g.Name(), r, debug.Stack())
			res, err = actool.Errorf(fmt.Sprintf("工具 %s 内部错误：%v（本次调用已失败，可换个参数或改用别的工具）", g.Name(), r)), nil
		}
	}()
	return g.CoreTool.Call(ctx, in, tc)
}
