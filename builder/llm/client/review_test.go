package client

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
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
