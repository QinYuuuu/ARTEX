package agenttool

import (
	"context"
	"encoding/json"
	"log"
	"slices"
	"strings"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/db"
	actool "github.com/Autumn-27/norma/tool"
)

// Resolve applies current catalog bindings and overrides after augmentation.
func (h *toolAssembler) Resolve(ctx context.Context, agentKey string, tools []actool.CoreTool) []actool.CoreTool {
	// bashInteractiveShellNote is appended to Bash's description ONLY for agents whose
	// interactive_shell is on, so Bash points at shell_open for interactive programs
	// without ever referencing a tool that isn't injected (§14.1/§14.2).
	const bashInteractiveShellNote = "\n\n需要【交互输入】的程序（msfconsole / ssh 交互登录 / mysql、psql、python 等 REPL / 密码或 yes/no 提示 / nc 反弹 shell）不要用 Bash（它没有 stdin、会卡住），改用 shell_open 开交互会话（用完 shell_close）。一次性、非交互命令仍用 Bash。"
	rows, err := h.catalog.ListTools(context.Background())
	if err != nil {
		log.Printf("[tools] 读取工具表失败，按代码默认放行: %v", err)
		return tools
	}
	byKey := make(map[string]*db.Tool, len(rows))
	for _, t := range rows {
		byKey[t.Key] = t
	}
	runInfo := agent.RunInfoFrom(ctx)
	resolve := func(t actool.CoreTool, row *db.Tool) actool.CoreTool {
		var schema map[string]any
		if len(row.Schema) > 0 {
			_ = json.Unmarshal(row.Schema, &schema)
		}
		return meterTool(agent.DecorateTool(t, row.Description, schema), h.usage, row.Key, agentKey, runInfo)
	}
	out := tools[:0:0]
	for _, t := range tools {
		row, known := byKey[t.Name()]
		if !known { // MCP/skill/host tool: no row → untouched
			out = append(out, t)
			continue
		}
		if !row.Enabled || !slices.Contains(row.Agents, agentKey) {
			continue // disabled globally or not bound to this agent → drop
		}
		out = append(out, resolve(t, row))
	}
	// inject: domain tools bound to this agent in the DB but absent from the
	// incoming list. Covers agents (Auto, custom) whose base only has DefaultTools
	// and therefore never includes ToolSet-backed domain tools. Per-task instances
	// in the base always win: inList is built from the original incoming list so a
	// worker's own upsert_asset is never shadowed by the shared registry copy.
	if len(h.domainReg) > 0 {
		inList := make(map[string]bool, len(tools))
		for _, t := range tools {
			inList[t.Name()] = true
		}
		for _, row := range rows {
			if row.Kind == "shell" || !row.Enabled || !slices.Contains(row.Agents, agentKey) || inList[row.Key] {
				continue
			}
			inst, ok := h.domainReg[row.Key]
			if !ok {
				continue // not a domain tool; custom/host tools are supplied by the host
			}
			out = append(out, resolve(inst, row))
		}
	}
	// shell hints: user-defined kind="shell" tools are not callable — they are
	// environment declarations that tell the model which command-line tools are
	// installed. Collect the ones bound to this agent and append to Bash's description.
	var shellHints []string
	for _, row := range rows {
		if row.Kind == "shell" && row.Enabled && slices.Contains(row.Agents, agentKey) {
			shellHints = append(shellHints, "- "+row.Key+": "+row.Description)
		}
	}
	if len(shellHints) > 0 {
		note := "\n\n以下工具已安装在此 bash 环境中，可直接通过 Bash 调用：\n" + strings.Join(shellHints, "\n")
		for i, t := range out {
			if t.Name() == "Bash" {
				out[i] = agent.DecorateTool(t, t.Description()+note, t.InputSchema())
				break
			}
		}
	}
	// interactive shell: gated purely by the agent's interactive_shell flag (like
	// web_search), NOT by tools-table binding. When on, inject the 5 shell_* tools
	// and COUPLE the Bash description addendum so it points at shell_open — and never
	// dangles when off. See docs/交互式shell设计.md §14.2.
	if !actool.InteractiveShellDisabled() {
		if a, err := h.agents.GetAgentByKey(agentKey); err == nil && a != nil && a.InteractiveShell {
			out = append(out, actool.ShellSessionTools()...)
			for i, t := range out {
				if t.Name() == "Bash" {
					out[i] = agent.DecorateTool(t, t.Description()+bashInteractiveShellNote, t.InputSchema())
					break
				}
			}
		}
	}
	return out
}

// buildDomainReg builds a name→CoreTool registry from a shared ToolSet
// (asset stores, nil Blackboard, taskID=0). Used by Resolve to inject
// domain tools into agents (Auto, custom) that don't own a per-task ToolSet.
//
// Asset and company tools work without a Blackboard. Exploration tools report
// the missing task context through ToolSet.needExploration.
func buildDomainReg(options component.AgentOptions) map[string]actool.CoreTool {
	shared := agent.NewToolSet(nil, "")
	shared.SetAgentOptions(options)
	reg := make(map[string]actool.CoreTool)
	for _, t := range shared.AllDomainTools() {
		reg[t.Name()] = t
	}
	return reg
}
