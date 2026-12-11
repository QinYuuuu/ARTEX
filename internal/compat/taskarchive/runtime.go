// Package taskarchive forwards task metadata reads and worker notifications to
// the legacy owner. It owns no task state or background work.
package taskarchive

import (
	"errors"
	"sync"

	"github.com/Autumn-27/artex/config"
)

type Runtime interface {
	TaskSources(string) []int64
	NotifyWorker()
}

type Bindings struct {
	TaskSourcesFunc  func(string) []int64
	NotifyWorkerFunc func()
}

func (b Bindings) TaskSources(id string) []int64 { return b.TaskSourcesFunc(id) }
func (b Bindings) NotifyWorker()                 { b.NotifyWorkerFunc() }

var runtimes sync.Map

func Register(cfg *config.Config, b Bindings) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("task archive runtime ID is required")
	}
	if b.TaskSourcesFunc == nil || b.NotifyWorkerFunc == nil {
		return nil, errors.New("task archive bindings are incomplete")
	}
	id, value := cfg.RuntimeID, &b
	if _, loaded := runtimes.LoadOrStore(id, value); loaded {
		return nil, errors.New("task archive runtime is already registered")
	}
	return func() { runtimes.CompareAndDelete(id, value) }, nil
}

func Get(cfg *config.Config) (Runtime, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("task archive runtime ID is required")
	}
	value, ok := runtimes.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("task archive runtime is not initialized")
	}
	return *value.(*Bindings), nil
}
