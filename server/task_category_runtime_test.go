package server

import (
	"context"
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	categoryhandler "github.com/Autumn-27/artex/api/handler/taskcategory"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	legacy "github.com/Autumn-27/artex/internal/compat/taskcategory"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestTaskCategoryCommitBeforePublication(t *testing.T) {
	for _, tc := range []struct {
		name     string
		category *dto.TaskCategory
		failure  error
	}{
		{name: "rename", category: &dto.TaskCategory{ID: 3, Name: "after"}},
		{name: "delete"},
		{name: "failed rename", category: &dto.TaskCategory{ID: 3, Name: "after"}, failure: errors.New("write failed")},
		{name: "failed delete", failure: errors.New("delete failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id, otherID := int64(3), int64(4)
			task := &Task{ID: "7", CategoryID: &id, CategoryName: "before"}
			other := &Task{ID: "8", CategoryID: &otherID, CategoryName: "other"}
			m := &Manager{tasks: map[string]*Task{"7": task, "8": other, "9": {ID: "9"}}}
			err := m.commitTaskCategoryChange(id, func() (*dto.TaskCategory, error) {
				require.Equal(t, "before", task.lifecycleSnapshot().CategoryName)
				if m.taskStateMu.TryLock() {
					m.taskStateMu.Unlock()
					t.Fatal("task state lock must cover persistence and publication")
				}
				return tc.category, tc.failure
			})
			if tc.failure != nil {
				require.ErrorIs(t, err, tc.failure)
				require.Equal(t, "before", task.lifecycleSnapshot().CategoryName)
				require.Equal(t, &id, task.lifecycleSnapshot().CategoryID)
			} else {
				require.NoError(t, err)
				if tc.category == nil {
					require.Nil(t, task.lifecycleSnapshot().CategoryID)
					require.Empty(t, task.lifecycleSnapshot().CategoryName)
				} else {
					require.Equal(t, "after", task.lifecycleSnapshot().CategoryName)
					require.Equal(t, &id, task.lifecycleSnapshot().CategoryID)
				}
			}
			require.Equal(t, "other", other.lifecycleSnapshot().CategoryName)
			require.Nil(t, m.tasks["9"].lifecycleSnapshot().CategoryID)
			require.True(t, m.taskStateMu.TryLock(), "lock must be released on success and failure")
			m.taskStateMu.Unlock()
		})
	}
}

func TestTaskCategoryRuntimeLifecycle(t *testing.T) {
	id := int64(3)
	task := &Task{ID: "7", CategoryID: &id, CategoryName: "before", Status: "done"}
	s := &Server{m: &Manager{tasks: map[string]*Task{"7": task}}, ctx: t.Context(), engine: NewEngine(nil)}
	cfg, err := s.httpConfig()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.m.Close()) })
	for range 2 {
		_, err := categoryhandler.New(cfg)
		require.NoError(t, err)
	}
	runtime, err := legacy.Get(cfg)
	require.NoError(t, err)
	require.NoError(t, runtime.CommitChange(id, func() (*dto.TaskCategory, error) { return &dto.TaskCategory{ID: id, Name: "after"}, nil }))
	require.Equal(t, "after", task.lifecycleSnapshot().CategoryName)
	require.False(t, s.engine.Started("7"))
	require.NoError(t, s.m.Close())
	_, err = legacy.Get(cfg)
	require.ErrorContains(t, err, "not initialized")
}

func TestTaskCategoryRenameOrderedWithAssignment(t *testing.T) {
	id, nextID := int64(3), int64(4)
	task := &Task{ID: "7", CategoryID: &id, CategoryName: "before"}
	store := mockdb.NewMockTaskCategoryStore(t)
	m := &Manager{tasks: map[string]*Task{"7": task}, taskCategories: store}
	entered, finish := make(chan struct{}), make(chan struct{})
	renamed := make(chan error, 1)
	go func() {
		renamed <- m.commitTaskCategoryChange(id, func() (*dto.TaskCategory, error) {
			close(entered)
			<-finish
			return &dto.TaskCategory{ID: id, Name: "renamed"}, nil
		})
	}()
	<-entered
	// Reassignment must observe the completed rename before doing its own write.
	// It uses the same owner and lock even though the HTTP components are separate.
	observed := make(chan string, 1)
	store.EXPECT().SetTask(mock.Anything, int64(7), &nextID).Run(func(context.Context, int64, *int64) {
		observed <- task.lifecycleSnapshot().CategoryName
	}).Return(&db.TaskCategory{ID: nextID, Name: "next"}, nil).Once()
	started, assigned := make(chan struct{}), make(chan error, 1)
	go func() { close(started); _, err := m.SetTaskCategory(t.Context(), "7", &nextID); assigned <- err }()
	<-started
	close(finish)
	require.NoError(t, <-renamed)
	require.NoError(t, <-assigned)
	require.Equal(t, "renamed", <-observed)
	require.Equal(t, &nextID, task.lifecycleSnapshot().CategoryID)
	require.Equal(t, "next", task.lifecycleSnapshot().CategoryName)
}
