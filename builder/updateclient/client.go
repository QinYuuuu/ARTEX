// Package updateclient fetches release metadata using the update transport.
package updateclient

import (
	"context"
	"net/http"

	"github.com/Autumn-27/artex/common/contracts"
	"github.com/Autumn-27/artex/selfupdate"
)

type Client interface {
	Latest(ctx context.Context, proxy string) (*contracts.Release, error)
}

type client struct {
	newHTTPClient func(string) *http.Client
}

// NewClient builds its own transport factory; it performs no network I/O.
func NewClient() Client { return &client{newHTTPClient: selfupdate.NewClient} }

func (c *client) Latest(ctx context.Context, proxy string) (*contracts.Release, error) {
	transport := c.newHTTPClient(proxy)
	defer transport.CloseIdleConnections()
	return selfupdate.FetchLatest(ctx, transport)
}
