// Package interceptruntime owns shared interception state and per-run call traces.
package interceptruntime

import (
	"errors"
	"regexp"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
)

// CompiledRule is an immutable cached rule prepared by the business component.
type CompiledRule struct {
	dto.InterceptRule
	PatternRE *regexp.Regexp
}
type ruleLoader func() ([]CompiledRule, map[string]bool, error)

type State struct {
	mu        sync.RWMutex
	rules     []CompiledRule
	tools     map[string]bool
	pendingMu sync.Mutex
	pending   map[int64]chan bool
}

func (s *State) Invalidate() { s.mu.Lock(); defer s.mu.Unlock(); s.rules = nil; s.tools = nil }
func (s *State) Rules(load ruleLoader) ([]CompiledRule, error) {
	s.mu.RLock()
	if s.rules != nil {
		out := s.rules
		s.mu.RUnlock()
		return out, nil
	}
	s.mu.RUnlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rules != nil {
		return s.rules, nil
	}
	rows, tools, err := load()
	if err != nil {
		return nil, err
	}
	s.rules, s.tools = rows, tools
	return rows, nil
}
func (s *State) ToolEnabled(name string, load ruleLoader) bool {
	s.mu.RLock()
	if s.tools != nil {
		enabled := s.tools[name]
		s.mu.RUnlock()
		return enabled
	}
	s.mu.RUnlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tools == nil {
		rows, tools, err := load()
		if err != nil {
			return false
		}
		s.rules, s.tools = rows, tools
	}
	return s.tools[name]
}
func (s *State) AddPending(id int64) <-chan bool {
	ch := make(chan bool, 1)
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	if s.pending == nil {
		s.pending = make(map[int64]chan bool)
	}
	s.pending[id] = ch
	return ch
}
func (s *State) RemovePending(id int64) {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	delete(s.pending, id)
}
func (s *State) ResolvePending(id int64, allow bool) {
	s.pendingMu.Lock()
	ch, ok := s.pending[id]
	delete(s.pending, id)
	s.pendingMu.Unlock()
	if ok {
		ch <- allow
	}
}

var states sync.Map

// Register publishes one runtime for an initialized application owner. Constructors
// only Get it; they never replace state or start another background worker.
func Register(cfg *config.Config) (func(), error) { return Bind(cfg, &State{}) }

// Bind publishes the existing owner's state under an HTTP runtime identity.
func Bind(cfg *config.Config, value *State) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("intercept runtime ID is required")
	}
	if value == nil {
		return nil, errors.New("intercept runtime state is required")
	}
	id := cfg.RuntimeID
	if _, loaded := states.LoadOrStore(id, value); loaded {
		return nil, errors.New("intercept runtime is already registered")
	}
	return func() { states.CompareAndDelete(id, value) }, nil
}
func Get(cfg *config.Config) (*State, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("intercept runtime ID is required")
	}
	value, ok := states.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("intercept runtime is not initialized")
	}
	return value.(*State), nil
}
