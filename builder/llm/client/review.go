package client

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	llmrec "github.com/Autumn-27/artex/builder/llm/record"
	"github.com/Autumn-27/artex/common/dto"
	appconfig "github.com/Autumn-27/artex/config"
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

// ReviewModels borrows provider resolution from the existing lifecycle owner.
// It owns no provider cache, limiter or database connection.
type ReviewModels struct {
	mu      sync.RWMutex
	resolve func(int64) (llm.Provider, bool)
}

func (m *ReviewModels) SetResolver(resolve func(int64) (llm.Provider, bool)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.resolve = resolve
}
func (m *ReviewModels) resolver() func(int64) (llm.Provider, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.resolve
}

var reviewModels sync.Map

// BindReviewModels publishes the owner's resolver under an application identity.
func BindReviewModels(cfg *appconfig.Config, models *ReviewModels) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("review model runtime ID is required")
	}
	if models == nil {
		return nil, errors.New("review model source is required")
	}
	id := cfg.RuntimeID
	if _, loaded := reviewModels.LoadOrStore(id, models); loaded {
		return nil, errors.New("review model source is already registered")
	}
	return func() { reviewModels.CompareAndDelete(id, models) }, nil
}

type reviewClient struct{ models *ReviewModels }

func NewReviewClient(cfg *appconfig.Config) (ReviewClient, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("review model runtime ID is required")
	}
	source, ok := reviewModels.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("review model source is not initialized")
	}
	return &reviewClient{models: source.(*ReviewModels)}, nil
}
func (c *reviewClient) Ready() bool { return c.models.resolver() != nil }
func (c *reviewClient) Complete(ctx context.Context, id int64, prompt string, input dto.InterceptReviewInput) (string, error) {
	resolve := c.models.resolver()
	if resolve == nil {
		return "", ErrReviewModelUnavailable
	}
	provider, ok := resolve(id)
	if !ok || provider == nil {
		return "", ErrReviewModelUnavailable
	}
	return ReviewCompletion(llmrec.WithWorker(ctx, "judge"), provider, prompt, input)
}
