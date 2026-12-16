package intercept

import (
	"context"
	"sync"

	llmclient "github.com/Autumn-27/artex/builder/llm/client"
	llmrec "github.com/Autumn-27/artex/builder/llm/record"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/norma/llm"
)

// Review providers become available only after task recovery. Each application
// uses the same binding for its rule cache, pending approvals and model source.
type ProfileSource interface {
	ProviderForProfile(int64) (llm.Provider, dto.ModelConfig, bool)
}

type reviewClient struct {
	mu    sync.RWMutex
	owner ProfileSource
}

func (s *State) ConnectReviews(owner ProfileSource) {
	s.reviews.mu.Lock()
	defer s.reviews.mu.Unlock()
	s.reviews.owner = owner
}

func (c *reviewClient) source() ProfileSource {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.owner
}

func (c *reviewClient) Ready() bool { return c.source() != nil }
func (c *reviewClient) Complete(ctx context.Context, id int64, prompt string, input dto.InterceptReviewInput) (string, error) {
	owner := c.source()
	if owner == nil {
		return "", llmclient.ErrReviewModelUnavailable
	}
	provider, _, ok := owner.ProviderForProfile(id)
	if !ok || provider == nil {
		return "", llmclient.ErrReviewModelUnavailable
	}
	return llmclient.ReviewCompletion(llmrec.WithWorker(ctx, "judge"), provider, prompt, input)
}
