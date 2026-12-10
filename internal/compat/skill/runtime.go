// Package skill borrows the existing Git sync owner during migration.
// It does not create a second sync service or own background work.
package skill

import (
	"errors"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
)

type Runtime interface {
	Root() string
	Status() (dto.SkillSyncStatus, bool)
	Start() error
}
type Bindings struct {
	RootFunc   func() string
	StatusFunc func() (dto.SkillSyncStatus, bool)
	StartFunc  func() error
}

func (b Bindings) Root() string { return b.RootFunc() }

func (b Bindings) Status() (dto.SkillSyncStatus, bool) { return b.StatusFunc() }

func (b Bindings) Start() error { return b.StartFunc() }

var runtimes sync.Map

func Register(cfg *config.Config, b Bindings) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("skill runtime ID is required")
	}
	if b.RootFunc == nil || b.StatusFunc == nil || b.StartFunc == nil {
		return nil, errors.New("skill bindings are incomplete")
	}
	id, value := cfg.RuntimeID, &b
	if _, loaded := runtimes.LoadOrStore(id, value); loaded {
		return nil, errors.New("skill runtime is already registered")
	}
	return func() { runtimes.CompareAndDelete(id, value) }, nil
}

func Get(cfg *config.Config) (Runtime, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("skill runtime ID is required")
	}
	value, ok := runtimes.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("skill runtime is not initialized")
	}
	return *value.(*Bindings), nil
}
