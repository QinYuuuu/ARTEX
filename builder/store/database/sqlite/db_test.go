package sqlite

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func TestNewDBValidation(t *testing.T) {
	for _, cfg := range []config.SQLite{
		{Path: "bad\x00path"},
		{Path: "  "},
	} {
		db, err := NewDB(t.Context(), cfg)
		require.Error(t, err)
		require.Nil(t, db)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	db, err := NewDB(ctx, config.SQLite{Path: ":memory:"})
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, db)
}

func TestMemoryDBTransactions(t *testing.T) {
	ctx := t.Context()
	db, err := NewDB(ctx, config.SQLite{Path: ":memory:"})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	require.Nil(t, GetDB())
	require.Equal(t, 1, db.BunDB.Stats().MaxOpenConnections)
	_, err = db.Core.ExecContext(ctx, "CREATE TABLE entries (value TEXT NOT NULL)")
	require.NoError(t, err)
	insert := func(ctx context.Context, op Operator) error {
		_, err := op.Core.NewInsert().Table("entries").Model(&map[string]any{"value": "test"}).Exec(ctx)
		return err
	}
	require.NoError(t, db.RunInTx(ctx, insert))

	failure := errors.New("rollback")
	err = db.RunInTx(ctx, func(ctx context.Context, tx Operator) error {
		require.NoError(t, tx.RunInTx(ctx, func(ctx context.Context, nested Operator) error {
			require.Equal(t, tx.Core, nested.Core)
			return insert(ctx, nested)
		}))
		return failure
	})
	require.ErrorIs(t, err, failure)
	require.PanicsWithValue(t, "abort", func() {
		_ = db.RunInTx(ctx, func(ctx context.Context, tx Operator) error {
			require.NoError(t, insert(ctx, tx))
			panic("abort")
		})
	})
	var values []string
	require.NoError(t, db.Core.NewSelect().Table("entries").Column("value").Scan(ctx, &values))
	require.Equal(t, []string{"test"}, values)
	require.NoError(t, db.Close())
	require.Error(t, db.BunDB.PingContext(ctx))
}

func TestSQLiteFileSettings(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "data #1%20", "index.sqlite")
	db, err := NewDB(ctx, config.SQLite{Path: path})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	require.FileExists(t, path)
	// Hold both connections so the second check cannot reuse the first.
	for range 2 {
		conn, err := db.BunDB.DB.Conn(ctx)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, conn.Close()) })
		var timeout int
		var mode string
		require.NoError(t, conn.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&timeout))
		require.Equal(t, 5000, timeout)
		require.NoError(t, conn.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode))
		require.Equal(t, "wal", mode)
	}
}

func TestSharedDBLifecycle(t *testing.T) {
	t.Cleanup(func() { require.NoError(t, CloseDB()) })
	require.Nil(t, GetDB())
	require.NoError(t, CloseDB())
	require.Error(t, InitDB(config.SQLite{}))
	require.Error(t, InitDB(config.SQLite{Path: t.TempDir()}))
	require.Nil(t, GetDB())
	invalid := filepath.Join(t.TempDir(), "invalid.sqlite")
	require.NoError(t, os.WriteFile(invalid, []byte("not a SQLite database"), 0o600))
	require.Error(t, InitDB(config.SQLite{Path: invalid}))
	require.Nil(t, GetDB())

	path := filepath.Join(t.TempDir(), "test.sqlite")
	cfg := config.Config{SQLite: config.SQLite{Path: path}}
	require.NoError(t, InitDB(cfg.SQLite))
	db := GetDB()
	require.NotNil(t, db)
	require.FileExists(t, path)
	require.Same(t, db, GetDB())

	ctx := t.Context()
	_, err := db.Core.ExecContext(ctx, "CREATE TABLE entries (value TEXT NOT NULL)")
	require.NoError(t, err)
	require.NoError(t, CloseDB())
	require.Nil(t, GetDB())
	require.Error(t, db.BunDB.PingContext(ctx))
	require.NoError(t, CloseDB())

	require.NoError(t, InitDB(cfg.SQLite))
	reopened := GetDB()
	require.NotSame(t, db, reopened)
	_, err = reopened.Core.NewSelect().Table("entries").Count(ctx)
	require.NoError(t, err)
}
