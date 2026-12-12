package llmruntime

import (
	"errors"
	"sync"

	"github.com/Autumn-27/artex/config"
)

// ProfileResolver validates one persisted profile without exposing providers,
// caches or limiters to callers.
type ProfileResolver interface {
	ProfileAvailable(int64) bool
}

var profileResolvers sync.Map

// BindProfileResolver publishes the application's profile validation under its
// runtime identity.
func BindProfileResolver(cfg *config.Config, resolver ProfileResolver) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("LLM profile runtime ID is required")
	}
	if resolver == nil {
		return nil, errors.New("LLM profile resolver is required")
	}
	id, value := cfg.RuntimeID, resolver
	if _, loaded := profileResolvers.LoadOrStore(id, value); loaded {
		return nil, errors.New("LLM profile resolver is already registered")
	}
	return func() { profileResolvers.CompareAndDelete(id, value) }, nil
}

// LookupProfileResolver resolves the published application resolver.
func LookupProfileResolver(cfg *config.Config) (ProfileResolver, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("LLM profile runtime ID is required")
	}
	value, ok := profileResolvers.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("LLM profile resolver is not initialized")
	}
	return value.(ProfileResolver), nil
}
