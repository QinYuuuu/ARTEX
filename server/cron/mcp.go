package cron

import (
	"context"
	"log/slog"

	mcpcomponent "github.com/Autumn-27/artex/component/mcp"
	"github.com/Autumn-27/artex/config"
)

func (g *Manager) StartMCPDiscovery(ctx context.Context, cfg *config.Config) bool {
	return g.Go(ctx, "mcp-discovery", func(ctx context.Context) {
		service, err := mcpcomponent.New(cfg)
		if err != nil {
			slog.Warn("initialize MCP discovery", "error", err)
			return
		}
		if err := service.DiscoverEmpty(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("discover MCP tools", "error", err)
		}
	})
}
