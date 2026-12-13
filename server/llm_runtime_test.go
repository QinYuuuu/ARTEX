package server

import (
	"testing"

	llmcomponent "github.com/Autumn-27/artex/component/llm"
	"github.com/Autumn-27/artex/db"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	"github.com/stretchr/testify/require"
)

func TestLLMComponentBorrowsPublishedModelOwner(t *testing.T) {
	require.Nil(t, db.GetDB())
	s := testServer(&Runtime{life: &Lifetime{}})
	t.Cleanup(s.shutdownForTest)
	s.ctx = t.Context()
	cfg, err := s.bindRuntime()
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
	s.shutdownForTest()
	_, err = llmruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}
