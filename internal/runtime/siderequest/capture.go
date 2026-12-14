package siderequest

import (
	"context"
	"encoding/json"
	"iter"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
)

// CloneRequest isolates nested message content, tool schemas and model options.
func CloneRequest(req llm.CompletionRequest) (llm.CompletionRequest, error) {
	b, err := json.Marshal(req)
	if err != nil {
		return llm.CompletionRequest{}, err
	}
	var out llm.CompletionRequest
	err = json.Unmarshal(b, &out)
	return out, err
}

type publisherKey struct{}
type captureKey struct{}
type attemptKey struct{}

// WithPublisher enables checkpoint capture for main-agent runs under ctx.
func WithPublisher(ctx context.Context, publish func(dto.SideQuestionSnapshot)) context.Context {
	return context.WithValue(ctx, publisherKey{}, publish)
}

type capture struct {
	mu      sync.Mutex
	parent  dto.SideQuestionParent
	runID   int64
	version int64
	publish func(dto.SideQuestionSnapshot)
	last    *dto.SideQuestionSnapshot
}

// AttachCapture marks only main-loop model calls. Compaction and other auxiliary
// completions must leave the main conversation checkpoint intact.
func AttachCapture(ctx context.Context, parent dto.SideQuestionParent, deps harness.QueryDeps, provider llm.Provider) (context.Context, harness.QueryDeps) {
	publish, _ := ctx.Value(publisherKey{}).(func(dto.SideQuestionSnapshot))
	if publish == nil {
		return ctx, deps
	}
	c := &capture{parent: parent, runID: time.Now().UnixNano(), publish: publish}
	stream, complete := deps.CallModel, deps.CallModelSync
	if stream == nil {
		stream = provider.Stream
	}
	if complete == nil {
		complete = provider.Complete
	}
	deps.CallModel = func(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
		return stream(context.WithValue(ctx, attemptKey{}, c), req)
	}
	deps.CallModelSync = func(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
		return complete(context.WithValue(ctx, attemptKey{}, c), req)
	}
	return context.WithValue(ctx, captureKey{}, c), deps
}

func (c *capture) save(req llm.CompletionRequest, model dto.SideQuestionModel) {
	cloned, err := CloneRequest(req)
	if err != nil {
		return // Snapshot failures must leave the main run unaffected.
	}
	c.mu.Lock()
	c.version++
	s := dto.SideQuestionSnapshot{Parent: c.parent, RunID: c.runID, Version: c.version, CapturedAt: time.Now().UTC(), Model: model, Request: cloned}
	c.last = &s
	c.mu.Unlock()
	c.publish(s)
}

// FinishCapture adds tool results that landed after the final model request. Norma's
// first API message is its host reminder, absent from Terminal.Messages.
func FinishCapture(ctx context.Context, messages []llm.Message) {
	c, _ := ctx.Value(captureKey{}).(*capture)
	if c == nil {
		return
	}
	c.mu.Lock()
	s := c.last
	c.mu.Unlock()
	if s == nil {
		return
	}
	req := s.Request
	var prefix []llm.Message
	if len(req.Messages) > 0 && strings.HasPrefix(req.Messages[0].Text(), "<system-reminder>") {
		prefix = append(prefix, req.Messages[0])
	}
	req.Messages = append(prefix, llm.MessagesForAPI(messages)...)
	c.save(req, s.Model)
}

type boundProvider struct {
	inner llm.Provider
	model dto.SideQuestionModel
}

func (p *boundProvider) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		c, _ := ctx.Value(attemptKey{}).(*capture)
		if c == nil {
			for ev, err := range p.inner.Stream(ctx, req) {
				if !yield(ev, err) {
					return
				}
			}
			return
		}
		c.save(req, p.model)
		acc := llm.NewAccumulator()
		failed := false
		complete := false
		for ev, err := range p.inner.Stream(ctx, req) {
			if err != nil {
				failed = true
			} else {
				acc.Add(ev)
				if ev.Type == llm.SEMessageStop {
					complete = true
				}
			}
			if !yield(ev, err) {
				return
			}
		}
		if !failed && complete && ctx.Err() == nil {
			msg := acc.Message()
			req.Messages = llm.MessagesForAPI(append(append([]llm.Message{}, req.Messages...), msg))
			c.save(req, p.model)
		}
	}
}

func (p *boundProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	c, _ := ctx.Value(attemptKey{}).(*capture)
	if c != nil {
		c.save(req, p.model)
	}
	msg, stop, usage, err := p.inner.Complete(ctx, req)
	if c != nil && err == nil && ctx.Err() == nil {
		req.Messages = llm.MessagesForAPI(append(append([]llm.Message{}, req.Messages...), msg))
		c.save(req, p.model)
	}
	return msg, stop, usage, err
}
