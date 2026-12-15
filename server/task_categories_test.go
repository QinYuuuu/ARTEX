package server

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestTaskCategoryRuntimeLifecycle(t *testing.T) {
	id := int64(3)
	task := taskWithLifecycleForTest(dto.TaskInfo{ID: "7"}, taskruntime.LifecycleSnapshot{CategoryID: &id, CategoryName: "before", Status: "done"})
	s := testServer(&Runtime{life: &Lifetime{}, registry: registryForTest("", task), ctx: t.Context(), engine: newEngine()})
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	t.Cleanup(s.shutdownForTest)
	runtime, err := taskruntime.Lookup(cfg)
	require.NoError(t, err)
	require.NoError(t, runtime.CommitCategoryChange(id, func() (*dto.TaskCategory, error) { return &dto.TaskCategory{ID: id, Name: "after"}, nil }))
	require.Equal(t, "after", task.SnapshotLifecycle().CategoryName)
	require.False(t, s.engine.Started("7"))
	s.shutdownForTest()
	_, err = taskruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}
