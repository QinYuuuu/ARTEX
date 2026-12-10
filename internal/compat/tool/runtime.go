// Package tool borrows narrow operations from the existing tool runtime owner.
package tool

import (
	"context"
	"errors"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
)

type Runtime interface {
	Defaults(string) (dto.ToolDefaults, bool)
	Test(context.Context, dto.ToolTestInput) dto.ToolTestResult
}
type Bindings struct {
	DefaultsFunc func(string) (dto.ToolDefaults, bool)
	TestFunc     func(context.Context, dto.ToolTestInput) dto.ToolTestResult
}

func (b Bindings) Defaults(key string) (dto.ToolDefaults, bool) { return b.DefaultsFunc(key) }

func (b Bindings) Test(ctx context.Context, in dto.ToolTestInput) dto.ToolTestResult {
	return b.TestFunc(ctx, in)
}

var runtimes sync.Map

func Register(cfg *config.Config, b Bindings) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("tool runtime ID is required")
	}
	if b.DefaultsFunc == nil || b.TestFunc == nil {
		return nil, errors.New("tool bindings are incomplete")
	}
	id, value := cfg.RuntimeID, &b
	if _, loaded := runtimes.LoadOrStore(id, value); loaded {
		return nil, errors.New("tool runtime is already registered")
	}
	return func() { runtimes.CompareAndDelete(id, value) }, nil
}

func Get(cfg *config.Config) (Runtime, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("tool runtime ID is required")
	}
	value, ok := runtimes.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("tool runtime is not initialized")
	}
	return *value.(*Bindings), nil
}
