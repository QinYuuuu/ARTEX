package server

import (
	"testing"

	llmcomponent "github.com/Autumn-27/artex/component/llm"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/llmruntime"
	"github.com/stretchr/testify/require"
)

func TestLLMComponentBorrowsPublishedModelOwner(t *testing.T) {
	require.Nil(t, db.GetDB())
	m := &Manager{}
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	s := &Server{m: m, ctx: t.Context()}
	cfg, err := s.httpConfig()
	require.NoError(t, err)
	for range 2 {
		models, err := llmruntime.Lookup(cfg)
		require.NoError(t, err)
		require.Same(t, s.modelRuntime(), models)
		component, err := llmcomponent.New(cfg)
		require.NoError(t, err)
		require.NotNil(t, component)
	}
	require.Nil(t, db.GetDB(), "component construction must not initialize the database")
	require.NoError(t, m.Close())
	_, err = llmruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}
