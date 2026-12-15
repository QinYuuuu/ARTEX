package llm

import (
	"context"
	"errors"
	"sync"

	llmclient "github.com/Autumn-27/artex/builder/llm/client"
	llmrec "github.com/Autumn-27/artex/builder/llm/record"
	"github.com/Autumn-27/artex/common/dto"
	appconfig "github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/norma/llm"
)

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

func NewReviewClient(cfg *appconfig.Config) (llmclient.ReviewClient, error) {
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
		return "", llmclient.ErrReviewModelUnavailable
	}
	provider, ok := resolve(id)
	if !ok || provider == nil {
		return "", llmclient.ErrReviewModelUnavailable
	}
	return llmclient.ReviewCompletion(llmrec.WithWorker(ctx, "judge"), provider, prompt, input)
}

// Connect enables review only after task recovery. Reviews reuse the model
// owner's cached providers without loading a profile during registration.
func (m *ReviewModels) Connect(owner *Runtime) {
	m.SetResolver(func(id int64) (llm.Provider, bool) {
		provider, _, ok := owner.ProviderForProfile(id)
		return provider, ok
	})
}
