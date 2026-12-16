// Package agenttool assembles the visible tools for each agent run.
package agenttool

import (
	"context"
	"path/filepath"
	"slices"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/runtime/hosttool"
	mcpruntime "github.com/Autumn-27/artex/internal/runtime/mcp"
	"github.com/Autumn-27/artex/internal/runtime/skillsync"
	"github.com/Autumn-27/norma/skill"
	actool "github.com/Autumn-27/norma/tool"
)

// toolAssembler is shared by agents of one application. Each Augment call
// owns its skill snapshot, deferred state and MCP session.
type toolAssembler struct {
	usage      db.UsageStore
	agents     db.AgentStore
	visibility db.VisibilityStore
	mcps       db.MCPStore
	catalog    db.ToolStore
	domainReg  map[string]actool.CoreTool
	skillDir   string
	skillSync  skillsync.Git
	openMCP    func(context.Context, []dto.MCPServer) ([]mcpruntime.ServerTools, func())
	hostTools  func() ([]actool.CoreTool, map[string][]string)
}

// New borrows the application's live resources. Each run owns its MCP session.
func New(cfg *config.Config, resources hosttool.Resources) (agent.ToolAssembler, error) {
	provider, err := hosttool.NewProvider(cfg, resources)
	if err != nil {
		return nil, err
	}
	return &toolAssembler{
		usage:      db.NewUsageStore(),
		agents:     db.NewAgentStore(),
		visibility: db.NewVisibilityStore(),
		mcps:       db.NewMCPStore(),
		catalog:    db.NewToolStore(),
		domainReg:  buildDomainReg(resources.Options),
		skillDir:   cfg.SkillDir,
		skillSync:  resources.Sync,
		openMCP: func(ctx context.Context, servers []dto.MCPServer) ([]mcpruntime.ServerTools, func()) {
			session := mcpruntime.Open(ctx, servers)
			return session.Servers(), session.Close
		},
		hostTools: provider.Tools,
	}, nil
}

func (h *toolAssembler) Augment(ctx context.Context, agentKey string) ([]actool.CoreTool, agent.DeferredInfo, func()) {
	root := h.skillDir
	if h.skillSync != nil {
		root = h.skillSync.Root()
	}
	a, err := h.agents.GetAgentByKey(agentKey)
	if err != nil || a == nil {
		return nil, agent.DeferredInfo{}, nil
	}
	var extra []actool.CoreTool

	// --- skills: load visible skills into reg (used for the Skill meta-tool
	// and to know which MCP servers are skill-gated). ---
	var reg *skill.Registry
	if names, _ := h.visibility.AgentSkillNames(ctx, a.ID); len(names) > 0 {
		nameSet := make(map[string]bool, len(names))
		for _, n := range names {
			nameSet[n] = true
		}
		if allReg, err := skill.LoadDir(root); err == nil && allReg != nil {
			reg = skill.NewRegistry()
			for _, s := range allReg.List() {
				// match by directory name (Base of Dir), not by skill display Name
				if s.Dir != "" && nameSet[filepath.Base(s.Dir)] {
					reg.Add(s)
				}
			}
			if len(reg.List()) == 0 {
				reg = nil
			}
		}
	}
	// A server named by any visible skill's `mcps:` is skill-gated: its tools
	// are deferred + locked (not in the global block) until that skill loads.
	gated := map[string]bool{}
	if reg != nil {
		for _, s := range reg.List() {
			for _, srv := range s.MCPs {
				gated[srv] = true
			}
		}
	}

	// --- mcp: connect enabled servers that are directly visible to this agent
	// OR skill-gated (named in a visible skill's mcps field). Directly-visible
	// and NOT gated → global (unlocked from session start). Skill-gated →
	// deferred until that skill is invoked (regardless of direct visibility).
	serverTools := map[string][]string{}
	var allNames, globalNames []string
	globalSet := map[string]bool{}
	mcpIDs, _ := h.visibility.AgentVisible(ctx, a.ID, "mcp")
	want := idSet(mcpIDs)
	all, _ := h.mcps.List(context.Background())
	var selected []dto.MCPServer
	direct := map[int64]bool{}
	for _, m := range all {
		if !m.Enabled || (!want[m.ID] && !gated[m.Name]) {
			continue
		}
		selected = append(selected, dto.MCPServer(*m))
		direct[m.ID] = want[m.ID] && !gated[m.Name]
	}
	servers, closeSession := h.openMCP(ctx, selected)
	for _, m := range servers {
		for _, t := range m.Tools {
			extra = append(extra, t)
			allNames = append(allNames, t.Name())
			serverTools[m.Name] = append(serverTools[m.Name], t.Name())
			if direct[m.ID] {
				globalNames = append(globalNames, t.Name())
				globalSet[t.Name()] = true
			}
		}
	}

	// Shared call-gate: global MCP tools are unlocked from the start; skill-gated
	// ones are unlocked when their skill loads (or replayed from history — C2).
	unlock := actool.NewUnlockSet(globalNames...)
	unlockSkill := func(skillName string) {
		if reg == nil {
			return
		}
		if s, ok := reg.Get(skillName); ok {
			for _, srv := range s.MCPs {
				unlock.Add(serverTools[srv]...)
			}
		}
	}

	// Skill meta-tool: on load, unlock the skill's MCPs and reveal their names
	// (the ones not already in the global block).
	if reg != nil {
		reg.OnInvoke = func(s skill.Skill) string {
			unlockSkill(s.Name)
			var reveal []string
			for _, srv := range s.MCPs {
				for _, n := range serverTools[srv] {
					if !globalSet[n] {
						reveal = append(reveal, n)
					}
				}
			}
			return actool.RenderDeferredToolsBlock(reveal)
		}
		// Attribute usage to this run even when the assembler is shared.
		extra = append(extra, meterSkillTool(reg.Tool(), h.usage, reg, a.Key, agent.RunInfoFrom(ctx)))
	}

	// host tools (traffic / orchestration / custom) — added to every agent's base;
	// Resolve then keeps them only for agents the tool is bound to. Custom
	// tools flagged deferred contribute their names to the deferred wiring so
	// their schema is withheld (SearchExtraTools/ExecuteExtraTool), same as MCP.
	if h.hostTools != nil {
		ht, deferredBinds := h.hostTools()
		extra = append(extra, ht...)
		for name, boundAgents := range deferredBinds {
			if !slices.Contains(boundAgents, a.Key) {
				continue // only defer names this agent is actually bound to
			}
			allNames = append(allNames, name)       // schema withheld from the prompt
			globalNames = append(globalNames, name) // advertised in the deferred block
			globalSet[name] = true
			if unlock != nil {
				unlock.Add(name) // global deferred → callable from the start
			}
		}
	}

	def := agent.DeferredInfo{
		Deferred:    allNames,
		GlobalNames: globalNames,
		Unlock:      unlock,
		UnlockSkill: unlockSkill,
	}
	return extra, def, closeSession
}

func idSet(ids []int64) map[int64]bool {
	m := make(map[int64]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}
