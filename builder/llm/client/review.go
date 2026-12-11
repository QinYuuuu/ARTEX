package client

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/norma/llm"
)

// ReviewCompletion sends one bounded review request and collects only response text.
func ReviewCompletion(ctx context.Context, prov llm.Provider, prompt string, input dto.InterceptReviewInput) (string, error) {
	user, err := json.Marshal(input)
	if err != nil {
		return "", err
	}
	return streamCollectText(ctx, prov, prompt, string(user))
}

// streamCollectText runs a single non-streaming-style completion (thinking off,
// low temperature, bounded output) and returns the concatenated text. The
// budget includes the explanation and complete closing JSON delimiters.
func streamCollectText(ctx context.Context, prov llm.Provider, system, user string) (string, error) {
	temp := 0.0
	req := llm.CompletionRequest{
		System:      []string{system},
		Messages:    []llm.Message{llm.UserText(user)},
		MaxTokens:   1024,
		Temperature: &temp,
		Thinking:    "disabled",
	}
	var sb strings.Builder
	for ev, err := range prov.Stream(ctx, req) {
		if err != nil {
			return "", err
		}
		if ev.Type == llm.SETextDelta {
			sb.WriteString(ev.Text)
		}
	}
	return sb.String(), nil
}

// ReviewClient sends a review through the owner's shared model providers.
// Policy, profile fallback and verdict parsing belong to the component.
type ReviewClient interface {
	Ready() bool
	Complete(context.Context, int64, string, dto.InterceptReviewInput) (string, error)
}

var ErrReviewModelUnavailable = errors.New("review model unavailable")
