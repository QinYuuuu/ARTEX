package llm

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
	require.ErrorIs(t, err, llmclient.ErrReviewModelUnavailable)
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
	for _, client := range []llmclient.ReviewClient{first, second} {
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
		require.ErrorIs(t, err, llmclient.ErrReviewModelUnavailable)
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

func TestReviewModelsConnectUsesSharedProvider(t *testing.T) {
	e, _, _ := agentFixture(t)
	m := &ReviewModels{}
	require.Nil(t, m.resolver())
	m.Connect(e.Runtime)
	resolve := m.resolver()
	require.NotNil(t, resolve)
	shared, _, ok := e.ProviderForProfile(1)
	require.True(t, ok)
	got, ok := resolve(1)
	require.True(t, ok)
	require.Same(t, shared, got)
	_, ok = resolve(999)
	require.False(t, ok)
}
