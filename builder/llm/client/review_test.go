package client

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	appconfig "github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/norma/llm"
	"github.com/stretchr/testify/require"
)

type reviewStream struct {
	request llm.CompletionRequest
	ctx     context.Context
	err     error
	calls   int
}

func (p *reviewStream) Stream(ctx context.Context, request llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	p.calls++
	p.ctx = ctx
	p.request = request
	return func(yield func(llm.StreamEvent, error) bool) {
		if !yield(llm.StreamEvent{Type: llm.SETextDelta, Text: "first"}, nil) {
			return
		}
		if p.err != nil {
			yield(llm.StreamEvent{}, p.err)
			return
		}
		if !yield(llm.StreamEvent{Type: llm.SEMessageDelta, Text: "ignored"}, nil) {
			return
		}
		yield(llm.StreamEvent{Type: llm.SETextDelta, Text: "second"}, nil)
	}
}
func (p *reviewStream) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	panic("unexpected non-streaming request")
}
func TestReviewProtocolAndErrors(t *testing.T) {
	p := &reviewStream{}
	ctx := t.Context()
	input := dto.InterceptReviewInput{Version: 4, Tool: "Read", Arguments: json.RawMessage(`{"path":"fixture"}`)}
	text, err := ReviewCompletion(ctx, p, "review policy", input)
	require.NoError(t, err)
	require.Equal(t, "firstsecond", text)
	require.Equal(t, ctx, p.ctx)
	require.Equal(t, 1024, p.request.MaxTokens)
	require.Equal(t, "disabled", p.request.Thinking)
	require.Equal(t, 0.0, *p.request.Temperature)
	require.Equal(t, []string{"review policy"}, p.request.System)
	require.Len(t, p.request.Messages, 1)
	raw, _ := json.Marshal(input)
	require.JSONEq(t, string(raw), p.request.Messages[0].Content[0].Text)
	p.err = context.Canceled
	text, err = ReviewCompletion(ctx, p, "review policy", input)
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, text)
	input.Arguments = json.RawMessage(`{`)
	_, err = ReviewCompletion(ctx, p, "review policy", input)
	require.Error(t, err)
	require.Equal(t, 2, p.calls)
	require.False(t, errors.Is(err, context.Canceled))
}

func TestReviewClientSharesPublishedProviders(t *testing.T) {
	cfg := &appconfig.Config{RuntimeID: t.Name()}
	_, err := NewReviewClient(cfg)
	require.Error(t, err)
	models := &ReviewModels{}
	release, err := BindReviewModels(cfg, models)
	require.NoError(t, err)
	defer release()
	_, err = BindReviewModels(cfg, &ReviewModels{})
	require.Error(t, err)
	first, err := NewReviewClient(cfg)
	require.NoError(t, err)
	second, err := NewReviewClient(cfg)
	require.NoError(t, err)
	require.False(t, first.Ready())
	_, err = first.Complete(t.Context(), 7, "policy", dto.InterceptReviewInput{})
	require.ErrorIs(t, err, ErrReviewModelUnavailable)
	provider := &reviewStream{}
	lookups := 0
	models.SetResolver(func(id int64) (llm.Provider, bool) {
		lookups++
		require.Equal(t, int64(7), id)
		return provider, true
	})
	require.True(t, first.Ready())
	require.True(t, second.Ready())
	require.Zero(t, lookups)
	for _, client := range []ReviewClient{first, second} {
		text, err := client.Complete(t.Context(), 7, "policy", dto.InterceptReviewInput{})
		require.NoError(t, err)
		require.Equal(t, "firstsecond", text)
	}
	require.Equal(t, 2, provider.calls)
	require.Equal(t, 2, lookups)
	release()
	_, err = NewReviewClient(cfg)
	require.Error(t, err)
	// A stale cleanup cannot unpublish a later owner with the same identity.
	replacement := &ReviewModels{}
	cleanup, err := BindReviewModels(cfg, replacement)
	require.NoError(t, err)
	defer cleanup()
	release()
	_, err = NewReviewClient(cfg)
	require.NoError(t, err)
}

func TestReviewClientUnavailableAndCancellation(t *testing.T) {
	models := &ReviewModels{}
	client := &reviewClient{models: models}
	for _, found := range []bool{true, false} {
		models.SetResolver(func(int64) (llm.Provider, bool) { return nil, found })
		_, err := client.Complete(t.Context(), 8, "policy", dto.InterceptReviewInput{})
		require.ErrorIs(t, err, ErrReviewModelUnavailable)
	}
	provider := &reviewStream{err: context.Canceled}
	models.SetResolver(func(int64) (llm.Provider, bool) { return provider, true })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	text, err := client.Complete(ctx, 8, "policy", dto.InterceptReviewInput{})
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorIs(t, provider.ctx.Err(), context.Canceled)
	require.Empty(t, text)
}
