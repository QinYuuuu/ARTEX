package agent

import (
	llmclient "github.com/Autumn-27/artex/builder/llm/client"
	"github.com/Autumn-27/norma/compaction"
)

// compactionConfig builds the agent-core compaction config for a context window
// in tokens. agentcore.NewSession wires the summarizer (same provider) when this
// is set on Options.Compaction.
func compactionConfig(windowTokens int) *compaction.Config {
	if windowTokens <= 0 {
		windowTokens = (llmclient.Config{}).CompactionWindow()
	}
	return &compaction.Config{ContextWindow: windowTokens}
}
