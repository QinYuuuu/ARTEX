package tasks

import (
	"errors"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// Exercise the component's commit callback and verify the values it hands
// to the registry. Publication under the state lock is covered in runtime/task.
func expectCategoryCommit(t *testing.T, registry *mockruntime.MockTaskRegistry, categoryID *int64, wantIDs []string, wantName string) *mock.Call {
	t.Helper()
	return registry.EXPECT().CommitCategoryAssignment(categoryID, mock.Anything).RunAndReturn(
		func(_ *int64, commit func() ([]string, string, error)) error {
			ids, name, err := commit()
			require.Equal(t, wantIDs, ids)
			require.Equal(t, wantName, name)
			return err
		}).Once()
}

func TestCategoryAssignmentReturnsPublishedSnapshot(t *testing.T) {
	next := int64(4)
	for _, tc := range []struct {
		name     string
		id       *int64
		row      *db.TaskCategory
		wantName string
	}{
		{"assign", &next, &db.TaskCategory{ID: next, Name: "after"}, "after"},
		{"clear", nil, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := mockdb.NewMockTaskCategoryStore(t)
			registry := mockruntime.NewMockTaskRegistry(t)
			queries := mockruntime.NewMockTaskReader(t)
			s := &service{queries: queries, registry: registry, categories: store}

			after := &taskruntime.TaskSnapshot{Info: dto.TaskInfo{ID: "7"}, Lifecycle: taskruntime.LifecycleSnapshot{CategoryID: tc.id, CategoryName: tc.wantName}, Status: "running"}
			mock.InOrder(
				registry.EXPECT().Exists("7").Return(true).Once(),
				expectCategoryCommit(t, registry, tc.id, []string{"7"}, tc.wantName),
				store.EXPECT().SetTask(t.Context(), int64(7), tc.id).Return(tc.row, nil).Once(),
				queries.EXPECT().Get("7").Return(after).Once(),
			)
			out, err := s.UpdateCategory(t.Context(), "7", dto.TaskCategoryPatch{Present: true, CategoryID: tc.id})
			require.NoError(t, err)
			require.Equal(t, tc.id, out.CategoryID)
			require.Equal(t, tc.wantName, out.CategoryName)
			require.Equal(t, "running", out.Status)
		})
	}
}

func TestCategoryAssignmentFailureDoesNotPublish(t *testing.T) {
	for _, batch := range []bool{false, true} {
		store := mockdb.NewMockTaskCategoryStore(t)
		registry := mockruntime.NewMockTaskRegistry(t)
		queries := mockruntime.NewMockTaskReader(t)
		s := &service{queries: queries, registry: registry, categories: store}
		expectCategoryCommit(t, registry, nil, nil, "")
		failure := errors.New("database write failed")
		var err error
		if batch {
			registry.EXPECT().Exists("7").Return(true)
			store.EXPECT().SetTasks(t.Context(), []int64{7}, (*int64)(nil)).Return(nil, nil, failure).Once()
			_, err = s.UpdateCategoryBatch(t.Context(), dto.TaskCategoryBatchInput{Present: true, TaskIDs: []string{"7"}})
		} else {
			registry.EXPECT().Exists("7").Return(true).Once()
			store.EXPECT().SetTask(t.Context(), int64(7), (*int64)(nil)).Return(nil, failure).Once()
			_, err = s.UpdateCategory(t.Context(), "7", dto.TaskCategoryPatch{Present: true})
		}
		require.ErrorIs(t, err, failure)
	}
}

func TestCategoryBatchUsesCommittedIDsAndMapsCategory(t *testing.T) {
	store := mockdb.NewMockTaskCategoryStore(t)
	registry := mockruntime.NewMockTaskRegistry(t)
	registry.EXPECT().Exists("7").Return(true).Once()
	registry.EXPECT().Exists("1").Return(true).Once()
	registry.EXPECT().Exists("2").Return(false).Once()
	s := &service{registry: registry, categories: store}
	next := int64(4)
	row := &db.TaskCategory{ID: next, Name: "after", TaskCount: 2, CreatedAt: time.Unix(100, 0), UpdatedAt: time.Unix(200, 0)}
	// Both IDs passed the in-memory check, but task 1 disappeared before commit.
	expectCategoryCommit(t, registry, &next, []string{"7"}, "after")
	store.EXPECT().SetTasks(t.Context(), []int64{7, 1}, &next).Return([]int64{7}, row, nil).Once()
	out, err := s.UpdateCategoryBatch(t.Context(), dto.TaskCategoryBatchInput{
		Present: true, CategoryID: &next, TaskIDs: []string{"007", "1", "7"},
	})
	require.NoError(t, err)
	require.Equal(t, []dto.TaskCategoryBatchItem{{ID: "7", OK: true}, {ID: "1", Error: "task not found"}}, out.Items)
	require.Equal(t, &dto.TaskCategory{ID: next, Name: "after", TaskCount: 2, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}, out.Category)

	// No eligible task means no Store call and a null category, even with an ID.
	out, err = s.UpdateCategoryBatch(t.Context(), dto.TaskCategoryBatchInput{
		Present: true, CategoryID: &next, TaskIDs: []string{"x", "2"},
	})
	require.NoError(t, err)
	require.Nil(t, out.Category)
	require.Equal(t, []dto.TaskCategoryBatchItem{{ID: "x", Error: "bad task id"}, {ID: "2", Error: "task not found"}}, out.Items)
}
