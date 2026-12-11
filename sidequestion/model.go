package sidequestion

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/norma/llm"
)

func ModelForConfig(cfg dto.ModelConfig, id int64, name string) Model {
	b, _ := json.Marshal([]any{cfg.Format, cfg.BaseURL, cfg.Model, cfg.ThinkingType, cfg.ReasoningEffort, cfg.Stream, cfg.MaxTokensField, cfg.SessionHeaderKey})
	h := sha256.Sum256(b)
	return Model{ProfileID: id, Name: name, Format: string(cfg.Format), Model: cfg.Model, Identity: hex.EncodeToString(h[:]), Streaming: cfg.Stream, WindowTokens: cfg.CompactionWindow()}
}

func BindConfig(p llm.Provider, cfg dto.ModelConfig, id int64, name string) llm.Provider {
	return Bind(p, ModelForConfig(cfg, id, name))
}
