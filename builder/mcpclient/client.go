// Package mcpclient adapts MCP transports without owning configuration or caches.
package mcpclient

import (
	"context"

	actool "github.com/Autumn-27/norma/tool"
)

// Client is one connected server. Its owner closes it after the last use.
type Client interface {
	Tools(context.Context) ([]actool.CoreTool, error)
	Close() error
}
