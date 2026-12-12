// Package conversation borrows narrow operations from the legacy runtime owner.
// It owns no mutable chat state and is removed when that runtime migrates.
package conversation

import (
	"context"
	"errors"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
)

type Runtime interface {
	CheckModel(dto.Conversation) error
	Start(dto.Conversation, string, []dto.ChatAttachment, string)
}

type Bindings struct {
	CheckModelFunc func(dto.Conversation) error
	StartFunc      func(dto.Conversation, string, []dto.ChatAttachment, string)
}

func (b Bindings) CheckModel(c dto.Conversation) error {
	return b.CheckModelFunc(c)
}

func (b Bindings) Start(c dto.Conversation, msg string, atts []dto.ChatAttachment, original string) {
	b.StartFunc(c, msg, atts, original)
}

type runtimeEntry struct {
	bindings Bindings
	ctx      context.Context
}

var runtimes sync.Map

func Register(cfg *config.Config, ctx context.Context, b Bindings) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("conversation runtime ID is required")
	}
	if ctx == nil {
		return nil, errors.New("conversation lifecycle context is required")
	}
	if b.CheckModelFunc == nil || b.StartFunc == nil {
		return nil, errors.New("conversation bindings are incomplete")
	}
	id, value := cfg.RuntimeID, &runtimeEntry{bindings: b, ctx: ctx}
	if _, loaded := runtimes.LoadOrStore(id, value); loaded {
		return nil, errors.New("conversation runtime is already registered")
	}
	return func() { runtimes.CompareAndDelete(id, value) }, nil
}

// Get borrows bindings and their application context from the same registration.
func Get(cfg *config.Config) (Runtime, context.Context, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, nil, errors.New("conversation runtime ID is required")
	}
	value, ok := runtimes.Load(cfg.RuntimeID)
	if !ok {
		return nil, nil, errors.New("conversation runtime is not initialized")
	}
	entry := value.(*runtimeEntry)
	return entry.bindings, entry.ctx, nil
}
