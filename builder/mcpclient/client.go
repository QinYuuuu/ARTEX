// Package mcpclient adapts MCP transports without owning configuration or caches.
package mcpclient

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/mcphttp"
	"github.com/Autumn-27/norma/mcp"
	actool "github.com/Autumn-27/norma/tool"
)

// Factory opens independent clients for configured MCP servers.
type Factory interface {
	Connect(context.Context, dto.MCPServer) (Client, error)
}

// Client is one connected server. Its owner closes it after the last use.
type Client interface {
	Tools(context.Context) ([]actool.CoreTool, error)
	Close() error
}

type factory struct{}

func NewFactory() Factory { return &factory{} }

// Connect opens one connection. The caller must close it after its last use.
func (f *factory) Connect(ctx context.Context, m dto.MCPServer) (Client, error) {
	switch m.Transport {
	case "stdio":
		if m.Command == "" {
			return nil, fmt.Errorf("stdio 传输缺少命令")
		}
		var args []string
		if len(m.Args) > 0 {
			_ = json.Unmarshal(m.Args, &args)
		}
		return mcp.NewStdioClient(ctx, m.Name, m.Command, stringMap(m.Env), args...)
	case "http":
		if m.URL == "" {
			return nil, fmt.Errorf("http 传输缺少 URL")
		}
		return mcphttp.New(ctx, m.Name, m.URL, stringMap(m.Env), m.Insecure)
	case "sse":
		if m.URL == "" {
			return nil, fmt.Errorf("sse 传输缺少 URL")
		}
		return mcphttp.NewSSE(ctx, m.Name, m.URL, stringMap(m.Env), m.Insecure)
	default:
		return nil, fmt.Errorf("未知传输方式 %q", m.Transport)
	}
}

func stringMap(raw json.RawMessage) map[string]string {
	out := map[string]string{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}
