package client

import (
	"context"
	"time"

	"github.com/Autumn-27/artex/common/dto"
)

// Client exposes model-management probes over the shared protocol implementation.
type Client interface {
	Validate(dto.LLMConfig) error
	Test(context.Context, dto.LLMConfig) (time.Duration, string, error)
	Models(context.Context, dto.LLMModelsInput) dto.LLMModelsResult
}

type client struct{}

func New() Client { return &client{} }

// Normalize shares the established provider names, endpoint trimming and defaults.
func Normalize(in dto.LLMConfig) dto.LLMConfig {
	c := ConfigFrom(in.Provider, in.Model, in.BaseURL, in.APIKey, in.Proxy)
	in.Provider, in.Model, in.BaseURL, in.APIKey, in.Proxy = c.Provider(), c.Model, c.BaseURL, c.APIKey, c.Proxy
	return in
}

func config(in dto.LLMConfig) Config {
	c := ConfigFrom(in.Provider, in.Model, in.BaseURL, in.APIKey, in.Proxy)
	c.RatePerSecond, c.RatePerMinute = in.RatePerSecond, in.RatePerMinute
	c.ContextWindowK = in.ContextWindowK
	c.ThinkingType, c.ReasoningEffort = in.ThinkingType, in.ReasoningEffort
	c.Stream, c.SessionHeaderKey = in.Streaming, in.SessionHeaderKey
	return c
}
func (c *client) Validate(in dto.LLMConfig) error {
	_, err := config(in).NewProvider()
	return err
}
func (c *client) Test(ctx context.Context, in dto.LLMConfig) (time.Duration, string, error) {
	return TestConnection(ctx, config(in))
}
