package db_test

import (
	"context"
	"testing"

	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestLogStorePostgres(t *testing.T) {
	pg := tests.InitTestDB(t)
	store := db.NewLogStoreWithDB(pg)
	ctx := t.Context()
	ids := make([]int64, 0, 3)
	for _, text := range []string{"one", "two", "three"} {
		id, err := store.Append(ctx, "info", "pg", text)
		require.NoError(t, err)
		ids = append(ids, id)
	}
	recent, err := store.Recent(ctx, 2)
	require.NoError(t, err)
	require.Len(t, recent, 2)
	require.Equal(t, ids[1], recent[0].ID)
	require.Equal(t, ids[2], recent[1].ID)
	require.False(t, recent[0].CreatedAt.IsZero())
	before, err := store.Before(ctx, ids[2], 2)
	require.NoError(t, err)
	require.Len(t, before, 2)
	require.Equal(t, ids[0], before[0].ID)
	require.Equal(t, ids[1], before[1].ID)
	zero, err := store.Recent(ctx, 0)
	require.NoError(t, err)
	require.Empty(t, zero)
	zero, err = store.Before(ctx, ids[2], 0)
	require.NoError(t, err)
	require.Empty(t, zero)
	// A zero cursor still applies the exclusive upper bound.
	empty, err := store.Before(ctx, 0, 2)
	require.NoError(t, err)
	require.Empty(t, empty)
	_, err = store.Recent(ctx, -1)
	require.ErrorContains(t, err, "LIMIT must not be negative")
	_, err = store.Before(ctx, ids[2], -1)
	require.ErrorContains(t, err, "LIMIT must not be negative")
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = store.Recent(cancelled, 2)
	require.ErrorIs(t, err, context.Canceled)
	_, err = store.Append(cancelled, "info", "", "cancelled")
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, db.NewLogStoreWithDB(nil))
}
