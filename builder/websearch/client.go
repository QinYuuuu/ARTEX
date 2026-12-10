// Package websearch adapts the search provider's connectivity probe.
package websearch

import (
	"context"

	actool "github.com/Autumn-27/norma/tool"
)

type Config struct {
	Backend         string
	Proxy           string
	BraveAPIKey     string
	TavilyAPIKey    string
	DeepSeekBaseURL string
	DeepSeekAPIKey  string
	DeepSeekModel   string
}

type Client interface {
	Probe(context.Context, Config, string, int) (int, error)
}

type client struct{}

func New() Client { return &client{} }

func (c *client) Probe(ctx context.Context, cfg Config, query string, limit int) (int, error) {
	results, err := actool.WebSearchProbe(ctx, actool.WebSearchConfig{
		Backend: cfg.Backend, Proxy: cfg.Proxy,
		BraveAPIKey: cfg.BraveAPIKey, TavilyAPIKey: cfg.TavilyAPIKey,
		DeepSeekBaseURL: cfg.DeepSeekBaseURL, DeepSeekAPIKey: cfg.DeepSeekAPIKey, DeepSeekModel: cfg.DeepSeekModel,
	}, query, limit)
	return len(results), err
}
