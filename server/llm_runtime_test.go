package server

import (
	"testing"

	llmcomponent "github.com/Autumn-27/artex/component/llm"
	triggercomponent "github.com/Autumn-27/artex/component/trigger"
	"github.com/Autumn-27/artex/db"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	triggerruntime "github.com/Autumn-27/artex/internal/runtime/trigger"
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

func TestTriggerComponentBorrowsPublishedRuntime(t *testing.T) {
	require.Nil(t, db.NewTriggerStore())
	s := testServer(&Runtime{life: &Lifetime{}})
	t.Cleanup(s.shutdownForTest)
	s.ctx = t.Context()
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	queue, err := triggerruntime.Lookup(cfg)
	require.NoError(t, err)
	for range 2 {
		triggers, err := triggercomponent.New(cfg)
		require.NoError(t, err)
		triggers.Init()
		triggers.Tick()
		current, err := triggerruntime.Lookup(cfg)
		require.NoError(t, err)
		require.Same(t, queue, current)
	}
	require.Nil(t, db.GetDB())
	s.shutdownForTest()
	_, err = triggercomponent.New(cfg)
	require.ErrorContains(t, err, "not initialized")
}
