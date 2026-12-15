package taskcategory

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestNameValidationBeforeStoreOrRuntime(t *testing.T) {
	for _, name := range []string{"", " \t\n\u3000", strings.Repeat("中", 81), "a" + strings.Repeat(" ", 80) + "b"} {
		t.Run(name, func(t *testing.T) {
			s := &service{store: mockdb.NewMockTaskCategoryStore(t)}
			_, err := s.Create(t.Context(), name)
			var app *apperrors.Error
			require.ErrorAs(t, err, &app)
			require.Equal(t, apperrors.Invalid, app.Kind)
			_, err = s.Rename(t.Context(), 7, name)
			require.ErrorAs(t, err, &app)
			require.Equal(t, apperrors.Invalid, app.Kind)
		})
	}
}

func TestCreateNormalizesAndMapsDTO(t *testing.T) {
	for _, name := range []string{"  a\t\n b\u3000 ", strings.Repeat("中", 80)} {
		store := mockdb.NewMockTaskCategoryStore(t)
		normalized := strings.Join(strings.Fields(name), " ")
		row := &db.TaskCategory{ID: 7, Name: normalized, NKey: "private", TaskCount: 3, CreatedAt: time.Unix(100, 0), UpdatedAt: time.Unix(200, 0)}
		store.EXPECT().Create(mock.Anything, normalized).Return(row, nil).Once()
		out, err := (&service{store: store}).Create(t.Context(), name)
		require.NoError(t, err)
		require.Equal(t, &dto.TaskCategory{ID: 7, Name: normalized, TaskCount: 3, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}, out)
	}
}

func TestListResultsAndFailure(t *testing.T) {
	store := mockdb.NewMockTaskCategoryStore(t)
	s := &service{store: store}
	store.EXPECT().List(mock.Anything).Return([]*db.TaskCategory{}, nil).Once()
	out, err := s.List(t.Context())
	require.NoError(t, err)
	require.NotNil(t, out)
	require.Empty(t, out)
	store.EXPECT().List(mock.Anything).Return([]*db.TaskCategory{{ID: 2, Name: "a"}, {ID: 1, Name: "b"}}, nil).Once()
	out, err = s.List(t.Context())
	require.NoError(t, err)
	require.EqualValues(t, 2, out[0].ID)
	require.EqualValues(t, 1, out[1].ID)
	failure := errors.New("query failed")
	store.EXPECT().List(mock.Anything).Return(nil, failure).Once()
	out, err = s.List(t.Context())
	require.ErrorIs(t, err, failure)
	require.Nil(t, out)
}

func TestMutationsCommitThroughRuntime(t *testing.T) {
	store := mockdb.NewMockTaskCategoryStore(t)
	locked := false
	var published []*dto.TaskCategory
	registry := mockruntime.NewMockTaskRegistry(t)
	registry.EXPECT().CommitCategoryChange(int64(7), mock.Anything).RunAndReturn(func(_ int64, commit func() (*dto.TaskCategory, error)) error {
		locked = true
		defer func() { locked = false }()
		row, err := commit()
		if err == nil {
			published = append(published, row)
		}
		return err
	}).Times(3)
	s := &service{store: store, registry: registry}
	store.EXPECT().Rename(mock.Anything, int64(7), "new name").Run(func(context.Context, int64, string) { require.True(t, locked) }).Return(&db.TaskCategory{ID: 7, Name: "new name"}, nil).Once()
	out, err := s.Rename(t.Context(), 7, " new\tname ")
	require.NoError(t, err)
	require.Equal(t, out, published[0])
	store.EXPECT().Delete(mock.Anything, int64(7)).Run(func(context.Context, int64) { require.True(t, locked) }).Return(true, nil).Once()
	require.NoError(t, s.Delete(t.Context(), 7))
	require.Nil(t, published[1])
	store.EXPECT().Delete(mock.Anything, int64(7)).Return(false, nil).Once()
	require.EqualError(t, s.Delete(t.Context(), 7), "task category not found")
	require.Len(t, published, 2)
}

func TestStoreErrorClassification(t *testing.T) {
	for _, tc := range []struct {
		err     error
		kind    apperrors.Kind
		message string
	}{
		{fmt.Errorf("wrapped: %w", db.ErrTaskCategoryInvalid), apperrors.Invalid, "wrapped: invalid task category"},
		{db.ErrTaskCategoryNameConflict, apperrors.Conflict, "分类名称已存在"},
		{db.ErrTaskCategoryNotFound, apperrors.NotFound, "task category not found"},
	} {
		t.Run(tc.message, func(t *testing.T) {
			store := mockdb.NewMockTaskCategoryStore(t)
			registry := mockruntime.NewMockTaskRegistry(t)
			registry.EXPECT().CommitCategoryChange(int64(7), mock.Anything).RunAndReturn(
				func(_ int64, commit func() (*dto.TaskCategory, error)) error {
					_, err := commit()
					return err
				}).Twice()
			s := &service{store: store, registry: registry}
			store.EXPECT().Create(mock.Anything, "x").Return(nil, tc.err).Once()
			store.EXPECT().Rename(mock.Anything, int64(7), "x").Return(nil, tc.err).Once()
			store.EXPECT().Delete(mock.Anything, int64(7)).Return(false, tc.err).Once()
			_, createErr := s.Create(t.Context(), "x")
			_, renameErr := s.Rename(t.Context(), 7, "x")
			for _, err := range []error{createErr, renameErr, s.Delete(t.Context(), 7)} {
				var app *apperrors.Error
				require.ErrorAs(t, err, &app)
				require.Equal(t, tc.kind, app.Kind)
				require.EqualError(t, err, tc.message)
			}
		})
	}
	failure := errors.New("write failed")
	require.ErrorIs(t, classify(failure), failure)
}
