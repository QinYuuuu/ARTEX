package tasks

import (
	"errors"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func constraintRegistry(t *testing.T) *mockruntime.MockTaskRegistry {
	t.Helper()
	registry := registryWithTask(t, "7")
	registry.EXPECT().ExplorationID("7").Return(70, true)
	return registry
}

func TestConstraintOperationsUseTaskExploration(t *testing.T) {
	store := mockdb.NewMockTaskConstraintStore(t)
	s := &service{registry: constraintRegistry(t), engine: admittingEngine(t, 3), constraints: store}
	store.EXPECT().ListConstraints(int64(70)).Return(nil, nil).Once()
	list, err := s.ListConstraints(t.Context(), "7")
	require.NoError(t, err)
	require.Equal(t, []dto.Constraint{}, list)

	store.EXPECT().AddConstraint(int64(70), "allow", "first", "human").Return(42, nil).Once()
	added, err := s.AddConstraint(t.Context(), "7", dto.ConstraintInput{Text: " first ", Kind: " ALLOW "})
	require.NoError(t, err)
	require.Equal(t, dto.Constraint{ID: "42", Kind: "allow", Text: "first", Origin: "human"}, added)

	created := time.Date(2026, 12, 12, 9, 10, 11, 123, time.FixedZone("offset", 8*3600))
	store.EXPECT().ListConstraints(int64(70)).Return([]db.Constraint{
		{ID: 42, Kind: "allow", Text: "first", Origin: "human", CreatedAt: created},
		{ID: 5, Kind: "deny", Text: "second", Origin: "system", CreatedAt: created},
	}, nil).Once()
	list, err = s.ListConstraints(t.Context(), "7")
	require.NoError(t, err)
	require.Equal(t, []dto.Constraint{
		{ID: "42", Kind: "allow", Text: "first", Origin: "human", TS: "2026-12-12T09:10:11+08:00"},
		{ID: "5", Kind: "deny", Text: "second", Origin: "system", TS: "2026-12-12T09:10:11+08:00"},
	}, list)

	store.EXPECT().UpdateConstraint(int64(70), int64(42), "deny", "edited").Return(nil).Once()
	edited, err := s.EditConstraint(t.Context(), "7", 42, dto.ConstraintInput{Kind: " Deny ", Text: " edited "})
	require.NoError(t, err)
	require.Equal(t, dto.Constraint{ID: "42", Kind: "deny", Text: "edited"}, edited)
	store.EXPECT().DeleteConstraint(int64(70), int64(42)).Return(nil).Once()
	require.NoError(t, s.DeleteConstraint(t.Context(), "7", 42))
}

func TestConstraintValidationAndAdmission(t *testing.T) {
	registry := registryWithTask(t, "7")
	engine := admittingEngine(t, 3)
	s := &service{registry: registry, engine: engine}
	_, err := s.AddConstraint(t.Context(), "7", dto.ConstraintInput{Text: " ", Kind: "allow"})
	require.EqualError(t, err, "约束内容不能为空")
	_, err = s.EditConstraint(t.Context(), "7", 3, dto.ConstraintInput{Text: "c", Kind: "maybe"})
	require.EqualError(t, err, "kind 必须是 allow 或 deny")
	for _, id := range []string{"", "active", "007", " 7 ", "8"} {
		registry.EXPECT().Exists(id).Return(false).Once()
		registry.EXPECT().ExplorationID(id).Return(0, false).Once()
		_, err = s.AddConstraint(t.Context(), id, dto.ConstraintInput{})
		require.Equal(t, apperrors.New(apperrors.NotFound, "task not found"), err)
		_, err = s.ListConstraints(t.Context(), id)
		require.Equal(t, apperrors.New(apperrors.NotFound, "task not found"), err)
	}
	registry.EXPECT().ExplorationID("7").Return(0, false).Once()
	err = s.DeleteConstraint(t.Context(), "7", 3)
	require.Equal(t, apperrors.New(apperrors.NotFound, "task not found"), err)
}

func TestConstraintWritesRejectDeletion(t *testing.T) {
	engine := mockruntime.NewMockEngine(t)
	engine.EXPECT().BeginOperation("7").Return(nil, false).Times(3)
	s := &service{registry: registryWithTask(t, "7"), engine: engine}
	_, err := s.AddConstraint(t.Context(), "7", dto.ConstraintInput{})
	require.Equal(t, apperrors.New(apperrors.Conflict, "任务正在删除,无法新增约束"), err)
	_, err = s.EditConstraint(t.Context(), "7", 42, dto.ConstraintInput{})
	require.Equal(t, apperrors.New(apperrors.Conflict, "任务正在删除,无法修改约束"), err)
	err = s.DeleteConstraint(t.Context(), "7", 42)
	require.Equal(t, apperrors.New(apperrors.Conflict, "任务正在删除,无法删除约束"), err)
}

func TestConstraintStoreErrors(t *testing.T) {
	s := &service{registry: constraintRegistry(t), engine: admittingEngine(t, 3), constraints: nil}
	_, err := s.ListConstraints(t.Context(), "7")
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Unavailable, app.Kind)

	store := mockdb.NewMockTaskConstraintStore(t)
	s.constraints = store
	failure := errors.New("store failed")
	in := dto.ConstraintInput{Text: "text", Kind: "allow"}
	store.EXPECT().ListConstraints(int64(70)).Return(nil, failure).Once()
	_, err = s.ListConstraints(t.Context(), "7")
	require.ErrorIs(t, err, failure)
	store.EXPECT().AddConstraint(int64(70), "allow", "text", "human").Return(0, failure).Once()
	_, err = s.AddConstraint(t.Context(), "7", in)
	require.ErrorIs(t, err, failure)
	store.EXPECT().UpdateConstraint(int64(70), int64(3), "allow", "text").Return(failure).Once()
	_, err = s.EditConstraint(t.Context(), "7", 3, in)
	require.ErrorIs(t, err, failure)
	store.EXPECT().DeleteConstraint(int64(70), int64(3)).Return(failure).Once()
	require.ErrorIs(t, s.DeleteConstraint(t.Context(), "7", 3), failure)
}
