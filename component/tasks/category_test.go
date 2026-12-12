package tasks

import (
	"context"
	"errors"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type categoryTask struct{ dto.Task }

func (t *categoryTask) TaskID() string { return t.ID }
func (t *categoryTask) UpdateCompanyIDs(update func([]int64) []int64) {
	t.CompanyIDs = update(t.CompanyIDs)
}
func (t *categoryTask) UpdateCategory(update func(*int64, string) (*int64, string)) {
	t.CategoryID, t.CategoryName = update(t.CategoryID, t.CategoryName)
}

func categoryService(t *testing.T) (*service, *mockdb.MockTaskCategoryStore, *categoryTask) {
	t.Helper()
	store := mockdb.NewMockTaskCategoryStore(t)
	task := &categoryTask{Task: dto.Task{ID: "7", CategoryID: ptr(int64(3)), CategoryName: "before"}}
	registry := &taskruntime.Registry{}
	registry.Write(func(tasks taskruntime.Writer) { tasks.Put(task) })
	runtime := mutationRuntime()
	runtime.GetFunc = func(id string) *dto.Task {
		if id != task.ID {
			return nil
		}
		out := task.Task
		return &out
	}
	return &service{runtime: runtime, categories: store, categoryRuntime: registry}, store, task
}

func TestCategoryAssignmentReturnsPublishedSnapshot(t *testing.T) {
	s, store, task := categoryService(t)
	next := int64(4)
	store.EXPECT().SetTask(mock.Anything, int64(7), &next).Run(func(context.Context, int64, *int64) {
		require.Equal(t, "before", task.CategoryName)
	}).Return(&db.TaskCategory{ID: next, Name: "after"}, nil).Once()
	out, err := s.UpdateCategory(t.Context(), "7", dto.TaskCategoryPatch{Present: true, CategoryID: &next})
	require.NoError(t, err)
	require.Equal(t, &next, out.CategoryID)
	require.Equal(t, "after", out.CategoryName)
	store.EXPECT().SetTask(mock.Anything, int64(7), (*int64)(nil)).Return(nil, nil).Once()
	out, err = s.UpdateCategory(t.Context(), "7", dto.TaskCategoryPatch{Present: true})
	require.NoError(t, err)
	require.Nil(t, out.CategoryID)
	require.Empty(t, out.CategoryName)
}

func TestCategoryAssignmentFailureDoesNotPublish(t *testing.T) {
	for _, batch := range []bool{false, true} {
		s, store, task := categoryService(t)
		failure := errors.New("database write failed")
		var err error
		if batch {
			store.EXPECT().SetTasks(mock.Anything, []int64{7}, (*int64)(nil)).Return(nil, nil, failure).Once()
			_, err = s.UpdateCategoryBatch(t.Context(), dto.TaskCategoryBatchInput{Present: true, TaskIDs: []string{"7"}})
		} else {
			store.EXPECT().SetTask(mock.Anything, int64(7), (*int64)(nil)).Return(nil, failure).Once()
			_, err = s.UpdateCategory(t.Context(), "7", dto.TaskCategoryPatch{Present: true})
		}
		require.ErrorIs(t, err, failure)
		require.Equal(t, int64(3), *task.CategoryID)
		require.Equal(t, "before", task.CategoryName)
	}
}

func TestCategoryBatchUsesCommittedIDsAndMapsCategory(t *testing.T) {
	s, store, task := categoryService(t)
	next := int64(4)
	row := &db.TaskCategory{ID: next, Name: "after", TaskCount: 2, CreatedAt: time.Unix(100, 0), UpdatedAt: time.Unix(200, 0)}
	// Both IDs passed the in-memory check, but task 1 disappeared before commit.
	store.EXPECT().SetTasks(mock.Anything, []int64{7, 1}, &next).Return([]int64{7}, row, nil).Once()
	out, err := s.UpdateCategoryBatch(t.Context(), dto.TaskCategoryBatchInput{
		Present: true, CategoryID: &next, TaskIDs: []string{"007", "1", "7"},
	})
	require.NoError(t, err)
	require.Equal(t, []dto.TaskCategoryBatchItem{{ID: "7", OK: true}, {ID: "1", Error: "task not found"}}, out.Items)
	require.Equal(t, &dto.TaskCategory{ID: next, Name: "after", TaskCount: 2, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}, out.Category)
	require.Equal(t, &next, task.CategoryID)
	require.Equal(t, "after", task.CategoryName)

	// No eligible task means no Store call and a null category, even with an ID.
	out, err = s.UpdateCategoryBatch(t.Context(), dto.TaskCategoryBatchInput{
		Present: true, CategoryID: &next, TaskIDs: []string{"x", "2"},
	})
	require.NoError(t, err)
	require.Nil(t, out.Category)
	require.Equal(t, []dto.TaskCategoryBatchItem{{ID: "x", Error: "bad task id"}, {ID: "2", Error: "task not found"}}, out.Items)
}
