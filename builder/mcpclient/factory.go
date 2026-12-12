package mcpclient

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/norma/mcp"
)

// Factory opens independent clients for configured MCP servers.
type Factory interface {
	Connect(context.Context, dto.MCPServer) (Client, error)
	ConnectScopeSentry(context.Context, dto.MCPServer) (ScopeSentryClient, error)
}

type mcpFactory struct{}

func NewFactory() Factory { return &mcpFactory{} }

// Connect opens one connection. The caller must close it after its last use.
func (f *mcpFactory) Connect(ctx context.Context, m dto.MCPServer) (Client, error) {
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
		return newHTTPClient(ctx, m.Name, m.URL, stringMap(m.Env), m.Insecure)
	case "sse":
		if m.URL == "" {
			return nil, fmt.Errorf("sse 传输缺少 URL")
		}
		return newSSEClient(ctx, m.Name, m.URL, stringMap(m.Env), m.Insecure)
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

// ConnectScopeSentry opens one ScopeSentry HTTP client; the caller closes it after the last use.
func (f *mcpFactory) ConnectScopeSentry(ctx context.Context, in dto.MCPServer) (ScopeSentryClient, error) {
	// ScopeSentry historically always uses HTTP, regardless of the stored transport.
	remote, err := newHTTPClient(ctx, in.Name, in.URL, stringMap(in.Env), in.Insecure)
	if err != nil {
		return nil, err
	}
	return &scopeSentryClient{remote: remote}, nil
}
