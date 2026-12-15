package sqlite

import (
	"path/filepath"
	"testing"

	"github.com/Autumn-27/artex/builder/store/database/sqlite/migrations"
	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func TestTrafficMigrations(t *testing.T) {
	ctx := t.Context()
	db, err := NewDB(ctx, config.SQLite{Path: ":memory:"})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	migrator := migrations.NewMigrator(db.BunDB)
	require.NoError(t, migrator.Init(ctx))
	group, err := migrator.Migrate(ctx)
	require.NoError(t, err)
	require.Len(t, group.Migrations, len(migrations.Migrations.Sorted()))
	_, err = db.BunDB.ExecContext(ctx, "INSERT INTO exchanges(id,path) VALUES('legacy','old/tree')")
	require.NoError(t, err)
	again, err := migrator.Migrate(ctx)
	require.NoError(t, err)
	require.True(t, again.IsZero())
	row, err := NewExchangeBodyStore(db).Get(ctx, "legacy")
	require.NoError(t, err)
	require.Equal(t, "old/tree", row.Path)
	require.False(t, row.HasBody)

	_, err = migrator.Rollback(ctx)
	require.NoError(t, err)
	var count int
	require.NoError(t, db.BunDB.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE name IN ('exchanges','exchange_bodies','blob_refs','ex_fts')").Scan(&count))
	require.Zero(t, count)
}

func TestFailedMigrationCanRetry(t *testing.T) {
	ctx := t.Context()
	cfg := config.SQLite{Path: filepath.Join(t.TempDir(), "index.sqlite")}
	db, err := NewDB(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	// The conflicting index name fails the initial migration after its first DDL.
	_, err = db.BunDB.ExecContext(ctx, "CREATE TABLE idx_ex_host (id TEXT)")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, CloseDB()) })
	require.ErrorContains(t, InitDB(cfg), "idx_ex_host")
	require.Nil(t, GetDB())
	var count int
	require.NoError(t, db.BunDB.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE name='exchanges'").Scan(&count))
	require.Zero(t, count)
	applied, err := migrations.NewMigrator(db.BunDB).AppliedMigrations(ctx)
	require.NoError(t, err)
	require.Empty(t, applied)
	_, err = db.BunDB.ExecContext(ctx, "DROP TABLE idx_ex_host")
	require.NoError(t, err)
	// A name conflict on the virtual table must also prevent publication.
	_, err = db.BunDB.ExecContext(ctx, "CREATE TABLE fixture (id TEXT)")
	require.NoError(t, err)
	_, err = db.BunDB.ExecContext(ctx, "CREATE INDEX ex_fts ON fixture(id)")
	require.NoError(t, err)
	require.ErrorContains(t, InitDB(cfg), "ex_fts")
	require.Nil(t, GetDB())
	_, err = db.BunDB.ExecContext(ctx, "DROP TABLE fixture")
	require.NoError(t, err)

	require.NoError(t, InitDB(cfg))
	ready := GetDB()
	require.NotNil(t, ready)
	applied, err = migrations.NewMigrator(ready.BunDB).AppliedMigrations(ctx)
	require.NoError(t, err)
	require.Len(t, applied, len(migrations.Migrations.Sorted()))
}
