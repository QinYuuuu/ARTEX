package intercept

import (
	"context"
	"iter"
	"testing"

	llmclient "github.com/Autumn-27/artex/builder/llm/client"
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

type testProfiles func(int64) (llm.Provider, bool)

func (f testProfiles) ProviderForProfile(id int64) (llm.Provider, dto.ModelConfig, bool) {
	p, ok := f(id)
	return p, dto.ModelConfig{}, ok
}

func TestReviewClientSharesPublishedProviders(t *testing.T) {
	cfg := &appconfig.Config{RuntimeID: t.Name()}
	release, err := Register(cfg)
	require.NoError(t, err)
	defer release()
	bound, err := lookup(cfg)
	require.NoError(t, err)
	first, err := LookupPolicy(cfg)
	require.NoError(t, err)
	second, err := LookupPolicy(cfg)
	require.NoError(t, err)
	client := first.(*engine).models
	require.False(t, client.Ready())
	_, err = client.Complete(t.Context(), 7, "policy", dto.InterceptReviewInput{})
	require.ErrorIs(t, err, llmclient.ErrReviewModelUnavailable)
	provider := &reviewStream{}
	lookups := 0
	bound.state.ConnectReviews(testProfiles(func(id int64) (llm.Provider, bool) {
		lookups++
		require.Equal(t, int64(7), id)
		return provider, true
	}))
	require.Zero(t, lookups)
	for _, policy := range []Policy{first, second} {
		c := policy.(*engine).models
		require.True(t, c.Ready())
		text, err := c.Complete(t.Context(), 7, "policy", dto.InterceptReviewInput{})
		require.NoError(t, err)
		require.Equal(t, "firstsecond", text)
	}
	require.Equal(t, 2, provider.calls)
	require.Equal(t, 2, lookups)
}

func TestReviewClientUnavailableAndCancellation(t *testing.T) {
	state := &State{}
	client := &state.reviews
	for _, found := range []bool{true, false} {
		state.ConnectReviews(testProfiles(func(int64) (llm.Provider, bool) { return nil, found }))
		_, err := client.Complete(t.Context(), 8, "policy", dto.InterceptReviewInput{})
		require.ErrorIs(t, err, llmclient.ErrReviewModelUnavailable)
	}
	provider := &reviewStream{err: context.Canceled}
	state.ConnectReviews(testProfiles(func(int64) (llm.Provider, bool) { return provider, true }))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	text, err := client.Complete(ctx, 8, "policy", dto.InterceptReviewInput{})
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorIs(t, provider.ctx.Err(), context.Canceled)
	require.Empty(t, text)
}
