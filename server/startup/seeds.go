package startup

import (
	"log/slog"
	"strings"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/builder/python"
	"github.com/Autumn-27/artex/db"
)

// SeedPrompts writes each built-in agent's code-default prompt body into
// agent_prompts on startup — first-insert only (SeedPromptIfEmpty is a no-op once
// any version exists), so the DB becomes the authoritative editable source while
// user edits survive restarts. Runs after seedBuiltins has created the agent rows.
func SeedPrompts(pg *db.DB) {
	for key, tmpl := range agent.BuiltinPromptSeeds() {
		a, err := pg.GetAgentByKey(key)
		if err != nil || a == nil {
			slog.Warn("seed prompt: agent unavailable", "agent", key, "error", err)
			continue
		}
		if err := pg.SeedPromptIfEmpty(a.ID, tmpl); err != nil {
			slog.Warn("seed prompt", "agent", key, "error", err)
		}
	}
}

// SeedPythonInterpreter stores the auto-detected interpreter on startup if unset
// (never clobbers a user-set value).
func SeedPythonInterpreter(pg *db.DB) {
	if v, ok, _ := pg.GetSetting("python_interpreter"); ok && strings.TrimSpace(v) != "" {
		return
	}
	if p := python.Detect(); p != "" {
		_ = pg.SetSetting("python_interpreter", p)
		slog.Info("detected Python interpreter", "path", p)
	}
}
