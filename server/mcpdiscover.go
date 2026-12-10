package server

import (
	"context"
	"log"

	"github.com/Autumn-27/artex/builder/mcpclient"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	mcpcomponent "github.com/Autumn-27/artex/component/mcp"
	"github.com/Autumn-27/artex/db"
)

// Legacy assembly only adapts the stored configuration to the transport client.
func connectMCP(ctx context.Context, m *db.MCPServer) (mcpclient.Client, error) {
	return mcpclient.NewFactory().Connect(ctx, dto.MCPServer(*m))
}

func (s *Server) mcpComponent() (component.MCP, error) {
	cfg, err := s.httpConfig()
	if err != nil {
		return nil, err
	}
	return mcpcomponent.New(cfg)
}

// startMCPDiscovery is called once by startup. Shutdown cancels and waits before
// closing the pool; constructing an HTTP handler or component starts no work.
func (s *Server) startMCPDiscovery() {
	service, err := s.mcpComponent()
	if err != nil {
		log.Printf("[mcp] 启动自动发现: 初始化失败: %v", err)
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	done := make(chan struct{})
	s.m.mu.Lock()
	if s.m.sideRequestsClosed {
		s.m.mu.Unlock()
		cancel()
		return
	}
	s.m.sideRequestReleases = append(s.m.sideRequestReleases, func() { cancel(); <-done })
	s.m.mu.Unlock()
	go func() {
		defer close(done)
		if err := service.DiscoverEmpty(ctx); err != nil && ctx.Err() == nil {
			log.Printf("[mcp] 启动自动发现: 读取列表失败: %v", err)
		}
	}()
}
