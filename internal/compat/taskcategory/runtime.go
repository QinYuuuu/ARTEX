// Package taskcategory borrows the legacy task owner's category mutation critical section.
// It owns no task state or locks and never performs database mutations itself.
package taskcategory

import (
	"errors"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
)

// CommitChange keeps persistence and publication ordered with task reassignment.
// The callback returns the renamed category, or nil for deletion. On error no
// task state is published. The existing owner retains all locks and task state.
type Runtime interface {
	CommitChange(int64, func() (*dto.TaskCategory, error)) error
}

type Bindings struct {
	CommitChangeFunc func(int64, func() (*dto.TaskCategory, error)) error
}

func (b Bindings) CommitChange(id int64, commit func() (*dto.TaskCategory, error)) error {
	return b.CommitChangeFunc(id, commit)
}

var runtimes sync.Map

func Register(cfg *config.Config, b Bindings) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("taskcategory runtime ID is required")
	}
	if b.CommitChangeFunc == nil {
		return nil, errors.New("taskcategory bindings are incomplete")
	}
	id, value := cfg.RuntimeID, &b
	if _, loaded := runtimes.LoadOrStore(id, value); loaded {
		return nil, errors.New("taskcategory runtime is already registered")
	}
	return func() { runtimes.CompareAndDelete(id, value) }, nil
}

func Get(cfg *config.Config) (Runtime, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("taskcategory runtime ID is required")
	}
	value, ok := runtimes.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("taskcategory runtime is not initialized")
	}
	return *value.(*Bindings), nil
}
