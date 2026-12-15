package server

import (
	"testing"

	"github.com/Autumn-27/artex/db"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	triggerruntime "github.com/Autumn-27/artex/internal/runtime/trigger"
	"github.com/stretchr/testify/require"
)

func TestModelRuntimeBindingLifecycle(t *testing.T) {
	require.Nil(t, db.GetDB())
	s := testServer(&Runtime{life: &Lifetime{}})
	t.Cleanup(s.shutdownForTest)
	s.ctx = t.Context()
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	models, err := llmruntime.Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, s.modelRuntime(), models)
	require.Nil(t, db.GetDB(), "runtime binding must not initialize the database")
	s.shutdownForTest()
	_, err = llmruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}

func TestTriggerRuntimeBindingLifecycle(t *testing.T) {
	require.Nil(t, db.GetDB())
	s := testServer(&Runtime{life: &Lifetime{}})
	t.Cleanup(s.shutdownForTest)
	s.ctx = t.Context()
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	queue, err := triggerruntime.Lookup(cfg)
	require.NoError(t, err)
	require.NotNil(t, queue)
	require.Nil(t, db.GetDB())
	s.shutdownForTest()
	_, err = triggerruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}
