// Package company borrows the legacy task owner's company deletion critical section.
// It owns no task state or locks and never performs database mutations itself.
package company

import (
	"errors"
	"sync"

	"github.com/Autumn-27/artex/config"
)

type Runtime interface {
	CommitDeletion(int64, func() (int64, error)) (int64, error)
}
type Bindings struct {
	CommitDeletionFunc func(int64, func() (int64, error)) (int64, error)
}

func (b Bindings) CommitDeletion(id int64, commit func() (int64, error)) (int64, error) {
	return b.CommitDeletionFunc(id, commit)
}

var runtimes sync.Map

func Register(cfg *config.Config, b Bindings) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("company runtime ID is required")
	}
	if b.CommitDeletionFunc == nil {
		return nil, errors.New("company bindings are incomplete")
	}
	id, value := cfg.RuntimeID, &b
	if _, loaded := runtimes.LoadOrStore(id, value); loaded {
		return nil, errors.New("company runtime is already registered")
	}
	return func() { runtimes.CompareAndDelete(id, value) }, nil
}

func Get(cfg *config.Config) (Runtime, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("company runtime ID is required")
	}
	value, ok := runtimes.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("company runtime is not initialized")
	}
	return *value.(*Bindings), nil
}
