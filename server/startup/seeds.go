package startup

import (
	"log"
	"log/slog"

	"github.com/Autumn-27/artex/agent"
	toolcomponent "github.com/Autumn-27/artex/component/tool"
	"github.com/Autumn-27/artex/db"
)

// SeedPrompts writes each built-in agent's code-default prompt body into
// agent_prompts on startup — first-insert only (SeedPromptIfEmpty is a no-op once
// any version exists), so the DB becomes the authoritative editable source while
// user edits survive restarts. Runs after seedBuiltins has created the agent rows.
func SeedPrompts(agents db.AgentStore) {
	for key, tmpl := range agent.BuiltinPromptSeeds() {
		a, err := agents.GetAgentByKey(key)
		if err != nil || a == nil {
			slog.Warn("seed prompt: agent unavailable", "agent", key, "error", err)
			continue
		}
		if err := agents.SeedPromptIfEmpty(a.ID, tmpl); err != nil {
			slog.Warn("seed prompt", "agent", key, "error", err)
		}
	}
}

// SeedBuiltins creates tool and agent rows before seeding their dependents.
func SeedBuiltins(pg *db.DB) {
	SeedBuiltinTools(db.NewToolSeedStoreWithDB(pg))
	SeedPrompts(db.NewAgentStore())
	SeedHostTools()
	if err := SeedFindingRetester(); err != nil {
		log.Printf("[retester] seed: %v", err)
	}
}

// SeedInterpreter runs after evidence collection has been scheduled.
func SeedInterpreter() {
	toolcomponent.NewInterpreter().Seed()
}
