// Package conversation borrows narrow operations from the legacy runtime owner.
// It owns no mutable chat state and is removed when that runtime migrates.
package conversation

import (
	"errors"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
)

type Runtime interface {
	Running([]int64) map[int64]bool
	ProfileReady(int64) bool
	PrepareMessage(dto.Conversation, string) (string, error)
	Acquire(int64) bool
	Cancel(int64) bool
	CancelSide(int64)
	Start(dto.Conversation, string, []dto.ChatAttachment, string)
}

type Bindings struct {
	RunningFunc        func([]int64) map[int64]bool
	ProfileReadyFunc   func(int64) bool
	PrepareMessageFunc func(dto.Conversation, string) (string, error)
	AcquireFunc        func(int64) bool
	CancelFunc         func(int64) bool
	CancelSideFunc     func(int64)
	StartFunc          func(dto.Conversation, string, []dto.ChatAttachment, string)
}

func (b Bindings) Running(ids []int64) map[int64]bool { return b.RunningFunc(ids) }

func (b Bindings) ProfileReady(id int64) bool { return b.ProfileReadyFunc(id) }

func (b Bindings) PrepareMessage(c dto.Conversation, msg string) (string, error) {
	return b.PrepareMessageFunc(c, msg)
}

func (b Bindings) Acquire(id int64) bool { return b.AcquireFunc(id) }

func (b Bindings) Cancel(id int64) bool { return b.CancelFunc(id) }

func (b Bindings) CancelSide(id int64) { b.CancelSideFunc(id) }

func (b Bindings) Start(c dto.Conversation, msg string, atts []dto.ChatAttachment, original string) {
	b.StartFunc(c, msg, atts, original)
}

var runtimes sync.Map

func Register(cfg *config.Config, b Bindings) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("conversation runtime ID is required")
	}
	if b.RunningFunc == nil || b.ProfileReadyFunc == nil || b.PrepareMessageFunc == nil || b.AcquireFunc == nil || b.CancelFunc == nil || b.CancelSideFunc == nil || b.StartFunc == nil {
		return nil, errors.New("conversation bindings are incomplete")
	}
	id, value := cfg.RuntimeID, &b
	if _, loaded := runtimes.LoadOrStore(id, value); loaded {
		return nil, errors.New("conversation runtime is already registered")
	}
	return func() { runtimes.CompareAndDelete(id, value) }, nil
}

func Get(cfg *config.Config) (Runtime, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("conversation runtime ID is required")
	}
	value, ok := runtimes.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("conversation runtime is not initialized")
	}
	return *value.(*Bindings), nil
}
