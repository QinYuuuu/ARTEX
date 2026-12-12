package llmruntime

import (
	"context"
	"iter"
	"sync"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/norma/llm"
	"github.com/stretchr/testify/require"
)

type directTestProvider struct{ model string }

func (*directTestProvider) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	panic("unused")
}
func (*directTestProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	panic("unused")
}

func TestDirectProviderPublicationKeepsConfigTogether(t *testing.T) {
	r := &Runtime{}
	p, _, ok := r.DirectProvider()
	require.False(t, ok)
	require.Nil(t, p)
	var wg sync.WaitGroup
	for _, name := range []string{"first", "second"} {
		wg.Go(func() {
			for range 100 {
				r.SetDirectProvider(&directTestProvider{model: name}, dto.ModelConfig{Model: name})
				p, cfg, ok := r.DirectProvider()
				if !ok || p.(*directTestProvider).model != cfg.Model {
					t.Error("provider/config publication was split")
				}
			}
		})
	}
	wg.Wait()
	r.SetDirectProvider(nil, dto.ModelConfig{})
	_, _, ok = r.DirectProvider()
	require.False(t, ok)
}
