// Package tool publishes an application's code-defined defaults and test executor.
package tool

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
)

type Tester interface {
	Test(context.Context, dto.ToolTestInput) dto.ToolTestResult
}

type Catalog struct {
	defaults map[string]dto.ToolDefaults
	tester   Tester
}

func cloneDefault(d dto.ToolDefaults) dto.ToolDefaults {
	d.Schema = slices.Clone(d.Schema)
	d.Agents = slices.Clone(d.Agents)
	return d
}

// Defaults returns a detached value, preserving nil versus empty agent lists.
func (c *Catalog) Defaults(key string) (dto.ToolDefaults, bool) {
	d, ok := c.defaults[key]
	return cloneDefault(d), ok
}

var catalogs sync.Map

// Bind keeps the first definition for a key, in the original reset lookup order.
func Bind(cfg *config.Config, defaults []dto.ToolDefaults, tester Tester) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("tool runtime ID is required")
	}
	if tester == nil {
		return nil, errors.New("tool tester is required")
	}
	id := cfg.RuntimeID
	c := &Catalog{defaults: make(map[string]dto.ToolDefaults, len(defaults)), tester: tester}
	for _, d := range defaults {
		if _, exists := c.defaults[d.Key]; !exists {
			c.defaults[d.Key] = cloneDefault(d)
		}
	}
	if _, loaded := catalogs.LoadOrStore(id, c); loaded {
		return nil, errors.New("tool runtime is already registered")
	}
	return func() { catalogs.CompareAndDelete(id, c) }, nil
}

func Lookup(cfg *config.Config) (*Catalog, Tester, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, nil, errors.New("tool runtime ID is required")
	}
	value, ok := catalogs.Load(cfg.RuntimeID)
	if !ok {
		return nil, nil, errors.New("tool runtime is not initialized")
	}
	c := value.(*Catalog)
	return c, c.tester, nil
}
