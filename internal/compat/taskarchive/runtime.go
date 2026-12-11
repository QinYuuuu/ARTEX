// Package taskarchive forwards task metadata reads and worker notifications to
// the legacy owner. It owns no task state or background work.
package taskarchive

import (
	"context"
	"errors"
	"sync"

	"github.com/Autumn-27/artex/config"
)

type Runtime interface {
	TaskSources(string) []int64
	NotifyWorker()
}

// WorkerRuntime exposes only runtime barriers and publication. Archive business
// rules, persistence and file operations belong to component/taskarchive.
type WorkerRuntime interface {
	Runtime
	BeginArchive(string) bool
	AbortArchive(string)
	DrainArchive(context.Context, string) error
	ForgetTask(string, int64)
	LoadRestoredTask(int64)
}

type Bindings struct {
	BeginArchiveFunc     func(string) bool
	AbortArchiveFunc     func(string)
	DrainArchiveFunc     func(context.Context, string) error
	ForgetTaskFunc       func(string, int64)
	LoadRestoredTaskFunc func(int64)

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

func (b Bindings) BeginArchive(id string) bool { return b.BeginArchiveFunc(id) }
func (b Bindings) AbortArchive(id string)      { b.AbortArchiveFunc(id) }
func (b Bindings) DrainArchive(ctx context.Context, id string) error {
	return b.DrainArchiveFunc(ctx, id)
}
func (b Bindings) ForgetTask(id string, n int64) { b.ForgetTaskFunc(id, n) }
func (b Bindings) LoadRestoredTask(id int64)     { b.LoadRestoredTaskFunc(id) }
func GetWorker(cfg *config.Config) (WorkerRuntime, error) {
	runtime, err := Get(cfg)
	if err != nil {
		return nil, err
	}
	b := runtime.(Bindings)
	if b.BeginArchiveFunc == nil || b.AbortArchiveFunc == nil || b.DrainArchiveFunc == nil || b.ForgetTaskFunc == nil || b.LoadRestoredTaskFunc == nil {
		return nil, errors.New("task archive worker bindings are incomplete")
	}
	return b, nil
}
