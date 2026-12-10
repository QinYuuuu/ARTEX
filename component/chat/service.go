// Package chat constructs the chat component from application configuration.
package chat

import (
	"fmt"

	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	legacy "github.com/Autumn-27/artex/internal/compat/chat"
)

// New borrows the legacy use cases while their runtime and stores migrate.
func New(cfg *config.Config) (component.Chat, error) {
	chat, err := legacy.Get(cfg)
	if err != nil {
		return nil, fmt.Errorf("create chat component: %w", err)
	}
	return chat, nil
}
