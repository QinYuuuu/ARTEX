// Package siderequest constructs the side-request component from configuration.
package siderequest

import (
	"fmt"

	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	legacy "github.com/Autumn-27/artex/internal/compat/siderequest"
)

// New borrows the use cases published by the legacy runtime owner. The bridge
// can be replaced here as stores and runtime operations migrate, without changing
// the Handler constructor or passing services through config.
func New(cfg *config.Config) (component.SideRequest, error) {
	requests, err := legacy.Get(cfg)
	if err != nil {
		return nil, fmt.Errorf("create side request component: %w", err)
	}
	return requests, nil
}
