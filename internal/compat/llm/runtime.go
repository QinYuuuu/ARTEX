// Package llm forwards narrow operations to the existing runtime owner. It owns
// no provider cache, limiter, health state or background work. Remove this binding
// when the model runtime moves out of server.
package llm

import (
	"errors"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
)

type Runtime interface {
	Current() (dto.LLMConfig, bool)
	CurrentProfileName() string
	InvalidateProfiles()
	ReapplyActive()
	ApplyConfig(in dto.LLMConfig) error
	LoadActive() bool
	ApplyRetryPolicy()
	HealthSnapshot() map[int64]dto.LLMHealthState
	ResetHealth(id int64)
	PoolSettings() (bool, bool)
	RestoreTasksAfterDelete()
}

type Bindings struct {
	CurrentFunc                 func() (dto.LLMConfig, bool)
	CurrentProfileNameFunc      func() string
	InvalidateProfilesFunc      func()
	ReapplyActiveFunc           func()
	ApplyConfigFunc             func(in dto.LLMConfig) error
	LoadActiveFunc              func() bool
	ApplyRetryPolicyFunc        func()
	HealthSnapshotFunc          func() map[int64]dto.LLMHealthState
	ResetHealthFunc             func(id int64)
	PoolSettingsFunc            func() (bool, bool)
	RestoreTasksAfterDeleteFunc func()
}

func (b Bindings) Current() (dto.LLMConfig, bool)               { return b.CurrentFunc() }
func (b Bindings) CurrentProfileName() string                   { return b.CurrentProfileNameFunc() }
func (b Bindings) InvalidateProfiles()                          { b.InvalidateProfilesFunc() }
func (b Bindings) ReapplyActive()                               { b.ReapplyActiveFunc() }
func (b Bindings) ApplyConfig(in dto.LLMConfig) error           { return b.ApplyConfigFunc(in) }
func (b Bindings) LoadActive() bool                             { return b.LoadActiveFunc() }
func (b Bindings) ApplyRetryPolicy()                            { b.ApplyRetryPolicyFunc() }
func (b Bindings) HealthSnapshot() map[int64]dto.LLMHealthState { return b.HealthSnapshotFunc() }
func (b Bindings) ResetHealth(id int64)                         { b.ResetHealthFunc(id) }
func (b Bindings) PoolSettings() (bool, bool)                   { return b.PoolSettingsFunc() }
func (b Bindings) RestoreTasksAfterDelete()                     { b.RestoreTasksAfterDeleteFunc() }

var runtimes sync.Map

func Register(cfg *config.Config, b Bindings) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("LLM runtime ID is required")
	}
	if b.CurrentFunc == nil || b.CurrentProfileNameFunc == nil || b.InvalidateProfilesFunc == nil || b.ReapplyActiveFunc == nil || b.ApplyConfigFunc == nil || b.LoadActiveFunc == nil || b.ApplyRetryPolicyFunc == nil || b.HealthSnapshotFunc == nil || b.ResetHealthFunc == nil || b.PoolSettingsFunc == nil || b.RestoreTasksAfterDeleteFunc == nil {
		return nil, errors.New("LLM bindings are incomplete")
	}
	id, value := cfg.RuntimeID, &b
	if _, loaded := runtimes.LoadOrStore(id, value); loaded {
		return nil, errors.New("LLM runtime is already registered")
	}
	return func() { runtimes.CompareAndDelete(id, value) }, nil
}
func Get(cfg *config.Config) (Runtime, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("LLM runtime ID is required")
	}
	value, ok := runtimes.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("LLM runtime is not initialized")
	}
	return *value.(*Bindings), nil
}
