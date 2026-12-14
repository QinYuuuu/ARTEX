package siderequest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/norma/llm"
)

// ModelForConfig identifies the selected model without persisting credentials.
func ModelForConfig(cfg dto.ModelConfig, id int64, name string) dto.SideQuestionModel {
	// Preserve field order for identities in persisted snapshots.
	b, _ := json.Marshal([]any{
		cfg.Format, cfg.BaseURL, cfg.Model, cfg.ThinkingType, cfg.ReasoningEffort,
		cfg.Stream, cfg.MaxTokensField, cfg.SessionHeaderKey,
	})
	h := sha256.Sum256(b)
	return dto.SideQuestionModel{
		ProfileID: id, Name: name, Format: string(cfg.Format), Model: cfg.Model,
		Identity: hex.EncodeToString(h[:]), Streaming: cfg.Stream, WindowTokens: cfg.CompactionWindow(),
	}
}

// BindProvider wraps a concrete provider before it enters a routing pool.
func BindProvider(p llm.Provider, cfg dto.ModelConfig, id int64, name string) llm.Provider {
	return &boundProvider{inner: p, model: ModelForConfig(cfg, id, name)}
}
