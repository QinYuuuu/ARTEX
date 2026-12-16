// Package settings owns shared runtime configuration and its locks.
package settings

import (
	"sync"

	"github.com/Autumn-27/artex/common/dto"
)

// State provides snapshots and publishes persisted settings for one application.
type State interface {
	RuntimeSnapshot() dto.SettingsState
	PublishTraffic(bool)
	PublishGlobalProxy(string)
	Snapshot() dto.WebSearchState
	Publish(dto.WebSearchUpdate)
}

// New creates the state owned by startup. Readers borrow it through Lookup.
func New() State { return &state{} }

type state struct {
	mu      sync.RWMutex
	value   dto.WebSearchState
	runtime dto.SettingsState
}

func (s *state) Snapshot() dto.WebSearchState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.value
}

// Publish changes only supplied fields after their persistence succeeds.
// Values are copied so callers cannot mutate shared state through input pointers.
func (s *state) Publish(in dto.WebSearchUpdate) {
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

// RuntimeSnapshot returns the capture and egress settings shared by all users.
func (s *state) RuntimeSnapshot() dto.SettingsState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.runtime
}

// PublishTraffic and PublishGlobalProxy publish persisted values before their
// external effects run. Neither method performs I/O while holding the state lock.
func (s *state) PublishTraffic(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runtime.TrafficCapture = on
}

func (s *state) PublishGlobalProxy(proxy string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runtime.GlobalProxy = proxy
}
