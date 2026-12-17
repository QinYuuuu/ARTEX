package update

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/Autumn-27/artex/builder/updateclient"
	"github.com/Autumn-27/artex/common/dto"
)

const (
	releaseTTL     = 30 * time.Minute
	releaseErrTTL  = 2 * time.Minute
	releaseTimeout = 20 * time.Second
)

type releaseCache struct {
	client updateclient.Client
	mu     sync.Mutex
	rel    *dto.Release
	err    error
	at     time.Time
}

// All update services share the cache and its lock across checks and installations.
var sharedReleaseCache = sync.OnceValue(func() *releaseCache {
	return &releaseCache{client: updateclient.NewClient()}
})

func (c *releaseCache) latest(ctx context.Context, proxy string, force bool) (*dto.Release, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !force {
		ttl := releaseTTL
		if c.err != nil {
			ttl = releaseErrTTL
		}
		if !c.at.IsZero() && time.Since(c.at) < ttl {
			return c.rel, c.err
		}
	}

	ctx, cancel := context.WithTimeout(ctx, releaseTimeout)
	defer cancel()
	rel, err := c.client.Latest(ctx, proxy)
	// A canceled browser request must not poison the shared cache.
	if err != nil && errors.Is(ctx.Err(), context.Canceled) {
		return c.rel, err
	}
	c.rel, c.err, c.at = rel, err, time.Now()
	return rel, err
}
