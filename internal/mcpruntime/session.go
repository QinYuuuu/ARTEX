// Package mcpruntime owns MCP connections for one agent run.
package mcpruntime

import (
	"context"
	"log"
	"sync"

	"github.com/Autumn-27/artex/builder/mcpclient"
	"github.com/Autumn-27/artex/common/dto"
	actool "github.com/Autumn-27/norma/tool"
)

type ServerTools struct {
	ID    int64
	Name  string
	Tools []actool.CoreTool
}

// Session retains every successfully opened connection until the run finishes,
// including connections whose initial tools/list failed.
type Session struct {
	servers   []ServerTools
	clients   []mcpclient.Client
	closeOnce sync.Once
}

func Open(ctx context.Context, servers []dto.MCPServer) *Session {
	return open(ctx, servers, mcpclient.NewFactory())
}

func open(ctx context.Context, servers []dto.MCPServer, factory mcpclient.Factory) *Session {
	s := &Session{}
	for _, server := range servers {
		client, err := factory.Connect(ctx, server)
		if err != nil {
			log.Printf("[mcp] %s 连接失败: %v", server.Name, err)
			continue
		}
		s.clients = append(s.clients, client)
		tools, err := client.Tools(ctx)
		if err != nil {
			log.Printf("[mcp] %s tools/list 失败: %v", server.Name, err)
			continue
		}
		s.servers = append(s.servers, ServerTools{ID: server.ID, Name: server.Name, Tools: tools})
	}
	return s
}

func (s *Session) Servers() []ServerTools { return s.servers }

func (s *Session) Close() {
	s.closeOnce.Do(func() {
		for _, client := range s.clients {
			_ = client.Close()
		}
	})
}
