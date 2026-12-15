package db

import (
	"context"
	"errors"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestTaskScopeStoreUninitialized(t *testing.T) {
	for name, connection := range map[string]*DB{"nil": nil, "empty": {}} {
		t.Run(name, func(t *testing.T) {
			store := NewTaskScopeStoreWithDB(connection)
			_, err := store.Upsert(t.Context(), dto.TaskScope{TaskID: 1, Kind: "keyword", Value: "fixture"})
			require.ErrorIs(t, err, ErrDBUninitialized)
			_, err = store.List(t.Context(), 1)
			require.ErrorIs(t, err, ErrDBUninitialized)
			_, err = store.ListWithSources(t.Context(), 1)
			require.ErrorIs(t, err, ErrDBUninitialized)
			_, err = store.Delete(t.Context(), 1, 1)
			require.ErrorIs(t, err, ErrDBUninitialized)
		})
	}
}

func TestTaskScopeStorePersistence(t *testing.T) {
	d, _ := initTestDB(t)
	ctx := t.Context()
	tasks := NewTaskStoreWithDB(d)
	grand, err := tasks.CreateTaskWithOptions("grand", "scope fixture", TaskCreateOptions{})
	require.NoError(t, err)
	source, err := tasks.CreateTaskWithOptions("source", "scope fixture", TaskCreateOptions{SourceTaskIDs: []int64{grand.ID}})
	require.NoError(t, err)
	current, err := tasks.CreateTaskWithOptions("current", "scope fixture", TaskCreateOptions{SourceTaskIDs: []int64{source.ID}})
	require.NoError(t, err)
	// No database/sql fallback is available to this store.
	store := NewTaskScopeStoreWithDB(&DB{Operator: d.Operator})
	empty, err := store.List(ctx, current.ID)
	require.NoError(t, err)
	require.NotNil(t, empty)
	require.Empty(t, empty)

	for _, taskID := range []int64{grand.ID, source.ID, current.ID} {
		added, err := store.Upsert(ctx, dto.TaskScope{TaskID: taskID, Kind: "ip", Net: "192.0.2.1/32"})
		require.NoError(t, err)
		require.True(t, added)
	}
	value, reason := "company's ?0 keyword", "manual 'reason' ?1"
	added, err := store.Upsert(ctx, dto.TaskScope{TaskID: current.ID, Kind: "keyword", Value: value, Source: "manual", Reason: reason})
	require.NoError(t, err)
	require.True(t, added)
	added, err = store.Upsert(ctx, dto.TaskScope{TaskID: current.ID, Kind: "keyword", Value: value, Source: "agent", Reason: "duplicate"})
	require.NoError(t, err)
	require.False(t, added)
	rows, err := store.List(ctx, current.ID)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, "192.0.2.1/32", rows[0].Net)
	require.Equal(t, "auto", rows[0].Source)
	require.Nil(t, rows[0].CompanyID)
	require.Empty(t, rows[0].Reason)
	require.Equal(t, value, rows[1].Value)
	require.Equal(t, reason, rows[1].Reason)
	require.Equal(t, "manual", rows[1].Source)

	inherited, err := store.ListWithSources(ctx, current.ID)
	require.NoError(t, err)
	require.Len(t, inherited, 3)
	require.Equal(t, current.ID, inherited[0].TaskID)
	require.Equal(t, current.ID, inherited[1].TaskID)
	require.Equal(t, source.ID, inherited[2].TaskID)
	deleted, err := store.Delete(ctx, source.ID, rows[1].ID)
	require.NoError(t, err)
	require.False(t, deleted, "a source task cannot delete the current task's scope")
	deleted, err = store.Delete(ctx, current.ID, rows[1].ID)
	require.NoError(t, err)
	require.True(t, deleted)
	deleted, err = store.Delete(ctx, current.ID, rows[1].ID)
	require.NoError(t, err)
	require.False(t, deleted)

	companyID, _, err := NewCompanyStoreWithDB(d).UpsertCompany("scope store company", "")
	require.NoError(t, err)
	added, err = store.Upsert(ctx, dto.TaskScope{TaskID: current.ID, Kind: "company", CompanyID: &companyID, Source: "manual"})
	require.NoError(t, err)
	require.True(t, added)
	rows, err = store.List(ctx, current.ID)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, &companyID, rows[1].CompanyID)
	require.Equal(t, "scope store company", rows[1].CompanyName)
}

func TestTaskScopeStoreUsesCallerTransaction(t *testing.T) {
	d, _ := initTestDB(t)
	ctx := t.Context()
	task, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("scope transaction", "rollback fixture", TaskCreateOptions{})
	require.NoError(t, err)
	store := NewTaskScopeStoreWithDB(d)
	rollback := errors.New("rollback scope fixture")
	check := func(t *testing.T, scopes TaskScopeStore) {
		t.Helper()
		added, err := scopes.Upsert(ctx, dto.TaskScope{TaskID: task.ID, Kind: "keyword", Value: "uncommitted"})
		require.NoError(t, err)
		require.True(t, added)
		rows, err := scopes.List(ctx, task.ID)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		inherited, err := scopes.ListWithSources(ctx, task.ID)
		require.NoError(t, err)
		require.Equal(t, rows, inherited)
		outside, err := store.List(ctx, task.ID)
		require.NoError(t, err)
		require.Empty(t, outside, "scope writes must not escape the caller's transaction")
	}
	t.Run("Bun", func(t *testing.T) {
		err := d.RunInTx(ctx, func(ctx context.Context, op Operator) error {
			check(t, NewTaskScopeStoreWithDB(&DB{Operator: op}))
			return rollback
		})
		require.ErrorIs(t, err, rollback)
	})
	t.Run("explicit transaction", func(t *testing.T) {
		tx, err := d.Core.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer tx.Rollback()
		check(t, NewTaskScopeStoreWithDB(&DB{Operator: Operator{Core: tx}}))
		require.NoError(t, tx.Rollback())
	})
	rows, err := store.List(ctx, task.ID)
	require.NoError(t, err)
	require.Empty(t, rows)
}
