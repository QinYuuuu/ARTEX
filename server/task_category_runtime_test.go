package server

import (
	"testing"

	categoryhandler "github.com/Autumn-27/artex/api/handler/taskcategory"
	"github.com/Autumn-27/artex/common/dto"
	categorycomponent "github.com/Autumn-27/artex/component/taskcategory"
	taskcomponent "github.com/Autumn-27/artex/component/tasks"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestTaskCategoryRuntimeLifecycle(t *testing.T) {
	id := int64(3)
	task := &Task{ID: "7", CategoryID: &id, CategoryName: "before", Status: "done"}
	s := &Server{m: &Manager{life: &Lifetime{}, taskRuntime: registryForTest(map[string]*Task{"7": task}, "")}, ctx: t.Context(), engine: NewEngine(nil)}
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.m.Close()) })
	for range 2 {
		_, err := categoryhandler.New(cfg)
		require.NoError(t, err)
	}
	runtime, err := taskruntime.Lookup(cfg)
	require.NoError(t, err)
	require.NoError(t, runtime.CommitCategoryChange(id, func() (*dto.TaskCategory, error) { return &dto.TaskCategory{ID: id, Name: "after"}, nil }))
	require.Equal(t, "after", task.lifecycleSnapshot().CategoryName)
	require.False(t, s.engine.Started("7"))
	require.NoError(t, s.m.Close())
	_, err = taskruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}

func TestTaskCategoryAssignmentsSharePublishedRegistry(t *testing.T) {
	m, err := newTestManager(t, t.TempDir(), "")
	require.NoError(t, err)
	task, err := m.CreateTaskWithOptions("category publication", "", db.TaskCreateOptions{})
	require.NoError(t, err)
	s := &Server{m: m, ctx: t.Context(), engine: NewEngine(m)}
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	categories, err := categorycomponent.New(cfg)
	require.NoError(t, err)
	category, err := categories.Create(t.Context(), "shared category")
	require.NoError(t, err)
	tasks, err := taskcomponent.New(cfg)
	require.NoError(t, err)
	out, err := tasks.UpdateCategory(t.Context(), task.ID, dto.TaskCategoryPatch{Present: true, CategoryID: &category.ID})
	require.NoError(t, err)
	require.Equal(t, category.Name, out.CategoryName)
	require.Equal(t, category.Name, task.lifecycleSnapshot().CategoryName)
	_, err = categories.Rename(t.Context(), category.ID, "renamed")
	require.NoError(t, err)
	require.Equal(t, "renamed", task.lifecycleSnapshot().CategoryName)
	// Another component must reuse the state published by both previous writes.
	another, err := taskcomponent.New(cfg)
	require.NoError(t, err)
	out, err = another.Get(t.Context(), task.ID)
	require.NoError(t, err)
	require.Equal(t, "renamed", out.CategoryName)
	batch, err := another.UpdateCategoryBatch(t.Context(), dto.TaskCategoryBatchInput{Present: true, TaskIDs: []string{task.ID}})
	require.NoError(t, err)
	require.Equal(t, []dto.TaskCategoryBatchItem{{ID: task.ID, OK: true}}, batch.Items)
	require.Nil(t, batch.Category)
	require.Nil(t, task.lifecycleSnapshot().CategoryID)
	require.Empty(t, task.lifecycleSnapshot().CategoryName)
	require.False(t, s.engine.Started(task.ID), "classification must not start task execution")
}
