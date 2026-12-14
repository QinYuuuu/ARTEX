package db_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestAssetInterceptStorePostgres(t *testing.T) {
	pg := tests.InitTestDB(t)
	s := db.NewAssetInterceptStoreWithDB(pg)
	ctx := t.Context()
	seeded, err := s.List(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, seeded)
	first, err := s.Create(ctx, db.AssetInterceptRule{ID: 9999, Enabled: false, Kind: "exact_domain", Pattern: "example.test", Note: "note", Builtin: true, Action: "allow"})
	require.NoError(t, err)
	require.NotEqual(t, int64(9999), first.ID)
	require.False(t, first.Enabled)
	require.False(t, first.Builtin)
	require.Empty(t, first.Action)
	require.False(t, first.CreatedAt.IsZero())
	require.Equal(t, first.CreatedAt, first.UpdatedAt)
	second, err := s.Create(ctx, db.AssetInterceptRule{Enabled: true, Kind: "cidr", Pattern: "192.0.2.0/24"})
	require.NoError(t, err)
	rows, err := s.List(ctx)
	require.NoError(t, err)
	require.Equal(t, seeded, rows[:len(seeded)])
	require.Equal(t, []db.AssetInterceptRule{second, first}, rows[len(seeded):])
	legacy, err := pg.ListAssetInterceptRules()
	require.NoError(t, err)
	require.Equal(t, rows, legacy)
	assets, err := db.NewAssetStoreWithDB(pg).ListAssetInterceptRules()
	require.NoError(t, err)
	require.Equal(t, rows, assets)

	updated, err := s.Update(ctx, first.ID, db.AssetInterceptRule{Enabled: true, Kind: "exact_ip", Pattern: "192.0.2.1", Note: "changed", Builtin: true})
	require.NoError(t, err)
	require.Equal(t, first.CreatedAt, updated.CreatedAt)
	require.True(t, updated.UpdatedAt.After(first.UpdatedAt))
	require.False(t, updated.Builtin)
	require.Equal(t, "changed", updated.Note)
	require.Equal(t, "192.0.2.1", updated.Pattern)
	require.NoError(t, s.Toggle(ctx, first.ID, false))
	rows, err = s.List(ctx)
	require.NoError(t, err)
	require.False(t, rows[len(rows)-1].Enabled)
	require.Equal(t, "exact_ip", rows[len(rows)-1].Kind)
	require.False(t, rows[len(rows)-1].UpdatedAt.Before(updated.UpdatedAt))

	// Built-in status survives editing, and built-ins remain deletable.
	builtin, err := s.Update(ctx, seeded[0].ID, db.AssetInterceptRule{Kind: "fuzzy_domain", Pattern: ".example.test"})
	require.NoError(t, err)
	require.True(t, builtin.Builtin)
	require.NoError(t, s.Delete(ctx, builtin.ID))
	require.NoError(t, s.Delete(ctx, first.ID))
	_, err = s.Update(ctx, first.ID, updated)
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.NoError(t, s.Delete(ctx, first.ID))
	require.NoError(t, s.Toggle(ctx, first.ID, true))
	_, err = s.Create(ctx, db.AssetInterceptRule{Kind: "invalid", Pattern: "x"})
	require.Error(t, err)

	// Store queries stay on the caller's executor inside a transaction.
	abort := errors.New("abort")
	var rolledBackID int64
	err = pg.RunInTx(ctx, func(ctx context.Context, op db.Operator) error {
		txStore := db.NewAssetInterceptStoreWithDB(&db.DB{Operator: op})
		row, err := txStore.Create(ctx, db.AssetInterceptRule{Kind: "exact_url", Pattern: "https://example.test/"})
		if err != nil {
			return err
		}
		rolledBackID = row.ID
		return abort
	})
	require.ErrorIs(t, err, abort)
	rows, err = s.List(ctx)
	require.NoError(t, err)
	for _, row := range rows {
		require.NotEqual(t, rolledBackID, row.ID)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = s.List(canceled)
	require.ErrorIs(t, err, context.Canceled)
	_, err = s.Create(canceled, updated)
	require.ErrorIs(t, err, context.Canceled)
	_, err = s.Update(canceled, second.ID, updated)
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorIs(t, s.Delete(canceled, second.ID), context.Canceled)
	require.ErrorIs(t, s.Toggle(canceled, second.ID, false), context.Canceled)
	require.Nil(t, db.NewAssetInterceptStoreWithDB(nil))
}
