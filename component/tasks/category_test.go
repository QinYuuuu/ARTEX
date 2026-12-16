package tasks

import (
	"errors"
	"testing"
	"time"

	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestCategoryAssignmentReturnsPublishedSnapshot(t *testing.T) {
	next := int64(4)
	for _, tc := range []struct {
		name     string
		id       *int64
		wantName string
	}{
		{"assign", &next, "after"},
		{"clear", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := mockruntime.NewMockTaskRegistry(t)
			s := &service{registry: registry}

			after := &taskruntime.TaskSnapshot{Info: dto.TaskInfo{ID: "7"}, Lifecycle: taskruntime.LifecycleSnapshot{CategoryID: tc.id, CategoryName: tc.wantName}, Status: "running"}
			mock.InOrder(
				registry.EXPECT().Exists("7").Return(true).Once(),
				registry.EXPECT().AssignCategory(t.Context(), "7", tc.id).Return(nil).Once(),
				registry.EXPECT().Get("7").Return(after).Once(),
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
		registry := mockruntime.NewMockTaskRegistry(t)
		s := &service{registry: registry}
		failure := errors.New("database write failed")
		var err error
		if batch {
			registry.EXPECT().Exists("7").Return(true)
			registry.EXPECT().AssignCategories(t.Context(), []string{"7"}, (*int64)(nil)).Return(nil, nil, failure).Once()
			_, err = s.UpdateCategoryBatch(t.Context(), dto.TaskCategoryBatchInput{Present: true, TaskIDs: []string{"7"}})
		} else {
			registry.EXPECT().Exists("7").Return(true).Once()
			registry.EXPECT().AssignCategory(t.Context(), "7", (*int64)(nil)).Return(failure).Once()
			_, err = s.UpdateCategory(t.Context(), "7", dto.TaskCategoryPatch{Present: true})
		}
		require.ErrorIs(t, err, failure)
	}
}

func TestCategoryBatchUsesCommittedIDsAndMapsCategory(t *testing.T) {
	registry := mockruntime.NewMockTaskRegistry(t)
	registry.EXPECT().Exists("7").Return(true).Once()
	registry.EXPECT().Exists("1").Return(true).Once()
	registry.EXPECT().Exists("2").Return(false).Once()
	s := &service{registry: registry}
	next := int64(4)
	row := &dto.TaskCategory{ID: next, Name: "after", TaskCount: 2, CreatedAt: time.Unix(100, 0), UpdatedAt: time.Unix(200, 0)}
	// Both IDs passed the in-memory check, but task 1 disappeared before commit.
	registry.EXPECT().AssignCategories(t.Context(), []string{"7", "1"}, &next).Return([]string{"7"}, row, nil).Once()
	out, err := s.UpdateCategoryBatch(t.Context(), dto.TaskCategoryBatchInput{
		Present: true, CategoryID: &next, TaskIDs: []string{"007", "1", "7"},
	})
	require.NoError(t, err)
	require.Equal(t, []dto.TaskCategoryBatchItem{{ID: "7", OK: true}, {ID: "1", Error: "task not found"}}, out.Items)
	require.Equal(t, &dto.TaskCategory{ID: next, Name: "after", TaskCount: 2, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}, out.Category)

	// No eligible task means no assignment and a null category, even with an ID.
	out, err = s.UpdateCategoryBatch(t.Context(), dto.TaskCategoryBatchInput{
		Present: true, CategoryID: &next, TaskIDs: []string{"x", "2"},
	})
	require.NoError(t, err)
	require.Nil(t, out.Category)
	require.Equal(t, []dto.TaskCategoryBatchItem{{ID: "x", Error: "bad task id"}, {ID: "2", Error: "task not found"}}, out.Items)
}
