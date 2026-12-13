// Package settings owns shared runtime configuration and its locks.
package settings

import (
	"sync"

	"github.com/Autumn-27/artex/common/dto"
)

// State is initialized at application startup and borrowed by settings readers.
// Its zero value represents disabled search with no credentials or proxy.
type State struct {
	mu    sync.RWMutex
	value dto.WebSearchState
}

func (s *State) Snapshot() dto.WebSearchState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.value
}

// Publish changes only supplied fields after their persistence succeeds.
// Values are copied so callers cannot mutate shared state through input pointers.
func (s *State) Publish(in dto.WebSearchUpdate) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if in.Enabled != nil {
		s.value.WebSearchEnabled = *in.Enabled
	}
	if in.Backend != nil {
		s.value.WebSearchBackend = *in.Backend
	}
	if in.BraveKey != nil {
		s.value.BraveKey = *in.BraveKey
	}
	if in.TavilyKey != nil {
		s.value.TavilyKey = *in.TavilyKey
	}
	if in.Proxy != nil {
		s.value.WebSearchProxy = *in.Proxy
	}
}
