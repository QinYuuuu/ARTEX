// Package status forwards read-only observations of the existing task/engine
// owner. It owns no task state, locks or background work.
package status

import (
	"errors"
	"sync"

	"github.com/Autumn-27/artex/config"
)

type TaskInfo struct {
	ID, Description, Goal string
	ExplorationID         int64
}

type EngineState struct {
	LastActivity int64
	Paused       bool
	ActiveCalls  int64
	Ready        bool
	Started      bool
}

// Task keeps a resolved task bound for the duration of one query, even if the
// globally active task changes while its database statistics are being read.
type Task interface {
	Info() TaskInfo
	Ready() bool
	State() EngineState
}

type Runtime interface {
	Ready() bool
	ResolveTask(string) (Task, bool)
}

type Bindings struct {
	ReadyFunc       func() bool
	ResolveTaskFunc func(string) (Task, bool)
}

func (b Bindings) Ready() bool                        { return b.ReadyFunc() }
func (b Bindings) ResolveTask(id string) (Task, bool) { return b.ResolveTaskFunc(id) }

var runtimes sync.Map

func Register(cfg *config.Config, b Bindings) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("status runtime ID is required")
	}
	if b.ReadyFunc == nil || b.ResolveTaskFunc == nil {
		return nil, errors.New("status bindings are incomplete")
	}
	id, value := cfg.RuntimeID, &b
	if _, loaded := runtimes.LoadOrStore(id, value); loaded {
		return nil, errors.New("status runtime is already registered")
	}
	return func() { runtimes.CompareAndDelete(id, value) }, nil
}

func Get(cfg *config.Config) (Runtime, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("status runtime ID is required")
	}
	value, ok := runtimes.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("status runtime is not initialized")
	}
	return *value.(*Bindings), nil
}
