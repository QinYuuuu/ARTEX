// Package settings forwards cache publication and effects to the existing owner.
// It owns no mutable settings, locks or background loops.
package settings

import (
	"errors"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
)

type Runtime interface {
	Snapshot() dto.SettingsState
	PublishTraffic(bool)
	PublishRecording(bool)
	PublishGlobalProxy(string) error
	PublishSearch(dto.WebSearchUpdate)
	InvalidateProfiles()
	Rebuild() error
	ReconcileConcurrency()
}

type Bindings struct {
	SnapshotFunc             func() dto.SettingsState
	PublishTrafficFunc       func(bool)
	PublishRecordingFunc     func(bool)
	PublishGlobalProxyFunc   func(string) error
	PublishSearchFunc        func(dto.WebSearchUpdate)
	InvalidateProfilesFunc   func()
	RebuildFunc              func() error
	ReconcileConcurrencyFunc func()
}

func (b Bindings) Snapshot() dto.SettingsState           { return b.SnapshotFunc() }
func (b Bindings) PublishTraffic(on bool)                { b.PublishTrafficFunc(on) }
func (b Bindings) PublishRecording(on bool)              { b.PublishRecordingFunc(on) }
func (b Bindings) PublishGlobalProxy(proxy string) error { return b.PublishGlobalProxyFunc(proxy) }
func (b Bindings) PublishSearch(in dto.WebSearchUpdate)  { b.PublishSearchFunc(in) }
func (b Bindings) InvalidateProfiles()                   { b.InvalidateProfilesFunc() }
func (b Bindings) Rebuild() error                        { return b.RebuildFunc() }
func (b Bindings) ReconcileConcurrency()                 { b.ReconcileConcurrencyFunc() }

var runtimes sync.Map

func Register(cfg *config.Config, b Bindings) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("settings runtime ID is required")
	}
	if b.SnapshotFunc == nil || b.PublishTrafficFunc == nil || b.PublishRecordingFunc == nil || b.PublishGlobalProxyFunc == nil || b.PublishSearchFunc == nil || b.InvalidateProfilesFunc == nil || b.RebuildFunc == nil || b.ReconcileConcurrencyFunc == nil {
		return nil, errors.New("settings bindings are incomplete")
	}
	id, value := cfg.RuntimeID, &b
	if _, loaded := runtimes.LoadOrStore(id, value); loaded {
		return nil, errors.New("settings runtime is already registered")
	}
	return func() { runtimes.CompareAndDelete(id, value) }, nil
}

func Get(cfg *config.Config) (Runtime, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("settings runtime ID is required")
	}
	value, ok := runtimes.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("settings runtime is not initialized")
	}
	return *value.(*Bindings), nil
}
