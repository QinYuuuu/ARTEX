package db_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/tests"
	appconfig "github.com/Autumn-27/artex/config"
	database "github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestNewDBRejectsInvalidConfiguration(t *testing.T) {
	for _, config := range []database.DBConfig{
		{Dialect: "unsupported", DSN: "postgres://localhost/artex"},
		{Dialect: database.DialectPostgres},
		{Dialect: database.DialectPostgres, DSN: "postgres://[invalid"},
	} {
		db, err := database.NewDB(t.Context(), config)
		require.Error(t, err)
		require.Nil(t, db)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	db, err := database.NewDB(ctx, database.DBConfig{
		Dialect: database.DialectPostgres, DSN: "postgres://localhost/artex?sslmode=disable",
	})
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, db)
}

func TestDBTransactions(t *testing.T) {
	db := tests.InitRawTestDB(t)
	ctx := t.Context()
	_, err := db.Core.ExecContext(ctx, "CREATE TABLE test_values (value text NOT NULL)")
	require.NoError(t, err)
	insert := func(ctx context.Context, op database.Operator, value string) error {
		_, err := op.Core.ExecContext(ctx, "INSERT INTO test_values(value) VALUES (?)", value)
		return err
	}
	require.NoError(t, db.RunInTx(ctx, func(ctx context.Context, op database.Operator) error {
		return insert(ctx, op, "committed")
	}))
	failure := errors.New("rollback requested")
	err = db.RunInTx(ctx, func(ctx context.Context, op database.Operator) error {
		if err := insert(ctx, op, "rolled back"); err != nil {
			return err
		}
		return failure
	})
	require.ErrorIs(t, err, failure)
	require.PanicsWithValue(t, "rollback panic", func() {
		_ = db.RunInTx(ctx, func(ctx context.Context, op database.Operator) error {
			require.NoError(t, insert(ctx, op, "panicked"))
			panic("rollback panic")
		})
	})
	var values []string
	require.NoError(t, db.Core.NewRaw("SELECT value FROM test_values").Scan(ctx, &values))
	require.Equal(t, []string{"committed"}, values)

	pool, ok := db.GetPGXPool()
	require.True(t, ok)
	var count int
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM test_values").Scan(&count))
	require.Equal(t, 1, count)
	require.NoError(t, db.Close())
	require.NoError(t, db.Close())
	require.Error(t, pool.Ping(ctx))
	require.Error(t, db.BunDB.PingContext(ctx))
}

func TestTestDBIsolation(t *testing.T) {
	first := tests.InitRawTestDB(t)
	second := tests.InitRawTestDB(t)
	ctx := t.Context()
	_, err := first.Core.ExecContext(ctx, "CREATE TABLE isolation_probe (id bigint)")
	require.NoError(t, err)
	var exists bool
	require.NoError(t, second.Core.NewRaw("SELECT to_regclass('public.isolation_probe') IS NOT NULL").Scan(ctx, &exists))
	require.False(t, exists, "fixtures must not share database state")
	require.Nil(t, database.GetDB(), "independent fixtures must not replace the shared connection")
}

func TestSharedDBLifecycle(t *testing.T) {
	config := tests.StartPostgres(t)
	t.Cleanup(func() { require.NoError(t, database.CloseDB()) })
	require.Nil(t, database.GetDB())
	require.NoError(t, database.CloseDB())
	require.ErrorIs(t, database.MigrateDB(t.Context()), database.ErrDBUninitialized)
	t.Setenv("ARTEX_CONFIG", filepath.Join(t.TempDir(), "missing.json"))
	t.Setenv("ARTEX_PG_DSN", "")
	require.ErrorContains(t, database.InitDB(&appconfig.Config{}), "database configuration")
	require.Nil(t, database.GetDB(), "failed initialization must not publish a connection")
	t.Setenv("ARTEX_PG_DSN", config.DSN)
	require.NoError(t, database.InitDB(&appconfig.Config{Database: appconfig.Database{DSN: config.DSN}}))
	require.Nil(t, database.GetDB(), "connection initialization must not publish an unmigrated database")
	observer, err := database.NewDB(t.Context(), config)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, observer.Close()) })
	var exists bool
	require.NoError(t, observer.BunDB.DB.QueryRow("SELECT to_regclass('public.agents') IS NOT NULL").Scan(&exists))
	require.False(t, exists, "InitDB must not apply schema or seeds")

	const callers = 8
	errorsCh := make(chan error, callers)
	connections := make(chan *database.DB, callers)
	var wg sync.WaitGroup
	for range callers {
		wg.Go(func() {
			if err := database.InitDB(&appconfig.Config{Database: appconfig.Database{DSN: config.DSN}}); err != nil {
				errorsCh <- err
				return
			}
			errorsCh <- database.MigrateDB(t.Context())
			connections <- database.GetDB()
		})
	}
	wg.Wait()
	close(errorsCh)
	close(connections)
	for err := range errorsCh {
		require.NoError(t, err)
	}
	shared := database.GetDB()
	require.NotNil(t, shared)
	for connection := range connections {
		require.Same(t, shared, connection)
	}
	different := config
	different.DSN += "&application_name=other"
	t.Setenv("ARTEX_PG_DSN", different.DSN)
	require.NoError(t, database.InitDB(&appconfig.Config{Database: appconfig.Database{DSN: config.DSN}}), "initialization must use the supplied snapshot instead of re-reading the environment")
	require.ErrorIs(t, database.InitDB(&appconfig.Config{Database: appconfig.Database{DSN: different.DSN}}), database.ErrDBAlreadyInitialized)
	t.Setenv("ARTEX_PG_DSN", config.DSN)
	require.Same(t, shared, database.GetDB())
	require.NoError(t, shared.BunDB.PingContext(t.Context()))
	var builtins int
	require.NoError(t, shared.BunDB.DB.QueryRow("SELECT count(*) FROM agents WHERE builtin").Scan(&builtins))
	require.Positive(t, builtins, "the shared pool must include schema and seeds before publication")
	for _, table := range []string{"llm_records", "llm_usage"} {
		var exists bool
		require.NoError(t, shared.BunDB.DB.QueryRow("SELECT to_regclass($1) IS NOT NULL", "public."+table).Scan(&exists))
		require.True(t, exists, "startup must initialize %s", table)
	}
	require.NoError(t, database.CloseDB())
	require.Nil(t, database.GetDB())
	require.Error(t, shared.BunDB.PingContext(t.Context()))
	require.NoError(t, database.InitDB(&appconfig.Config{Database: appconfig.Database{DSN: config.DSN}}))
	require.Nil(t, database.GetDB())
	require.NoError(t, database.MigrateDB(t.Context()))
	require.NotSame(t, shared, database.GetDB())
}

func TestSharedDBSchemaFailureAllowsRetry(t *testing.T) {
	config := tests.StartPostgres(t)
	t.Cleanup(func() { require.NoError(t, database.CloseDB()) })
	observer, err := database.NewDB(t.Context(), config)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, observer.Close()) })
	_, err = observer.BunDB.DB.Exec("CREATE TABLE companies (id bigint PRIMARY KEY)")
	require.NoError(t, err)
	config.DSN += "&application_name=artex_shared_schema_failure"
	t.Setenv("ARTEX_PG_DSN", config.DSN)
	require.NoError(t, database.InitDB(&appconfig.Config{Database: appconfig.Database{DSN: config.DSN}}))
	require.ErrorContains(t, database.MigrateDB(t.Context()), "apply schema")
	require.Nil(t, database.GetDB(), "failed schema initialization must not publish a pool")
	require.Eventually(t, func() bool {
		var count int
		err := observer.BunDB.DB.QueryRow("SELECT count(*) FROM pg_stat_activity WHERE application_name = $1", "artex_shared_schema_failure").Scan(&count)
		return err == nil && count == 0
	}, 5*time.Second, 10*time.Millisecond, "failed initialization must close its sessions")
	_, err = observer.BunDB.DB.Exec("DROP TABLE companies CASCADE")
	require.NoError(t, err)
	require.NoError(t, database.InitDB(&appconfig.Config{Database: appconfig.Database{DSN: config.DSN}}))
	require.NoError(t, database.MigrateDB(t.Context()))
	require.NotNil(t, database.GetDB())
	var builtins int
	require.NoError(t, database.GetDB().BunDB.DB.QueryRow("SELECT count(*) FROM agents WHERE builtin").Scan(&builtins))
	require.Positive(t, builtins)
}

func TestSharedDBCloseBeforeMigration(t *testing.T) {
	config := tests.StartPostgres(t)
	t.Cleanup(func() { require.NoError(t, database.CloseDB()) })
	observer, err := database.NewDB(t.Context(), config)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, observer.Close()) })
	config.DSN += "&application_name=artex_pending_migration"
	t.Setenv("ARTEX_PG_DSN", config.DSN)
	require.NoError(t, database.InitDB(&appconfig.Config{Database: appconfig.Database{DSN: config.DSN}}))
	require.Nil(t, database.GetDB())
	require.NoError(t, database.CloseDB())
	require.Eventually(t, func() bool {
		var count int
		err := observer.BunDB.DB.QueryRow("SELECT count(*) FROM pg_stat_activity WHERE application_name = $1", "artex_pending_migration").Scan(&count)
		return err == nil && count == 0
	}, 5*time.Second, 10*time.Millisecond, "CloseDB must release even an unpublished connection")
	require.ErrorIs(t, database.MigrateDB(t.Context()), database.ErrDBUninitialized)
	require.NoError(t, database.InitDB(&appconfig.Config{Database: appconfig.Database{DSN: config.DSN}}))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, database.MigrateDB(ctx), context.Canceled)
	require.Nil(t, database.GetDB())
	require.NoError(t, database.InitDB(&appconfig.Config{Database: appconfig.Database{DSN: config.DSN}}))
	require.NoError(t, database.MigrateDB(t.Context()))
	require.NotNil(t, database.GetDB())
}

func TestDBSQLAndBunCompatibility(t *testing.T) {
	db := tests.InitRawTestDB(t)
	ctx := t.Context()
	_, err := db.BunDB.DB.ExecContext(ctx, "CREATE TABLE compatibility_values (id bigint PRIMARY KEY, value text NOT NULL)")
	require.NoError(t, err)
	_, err = db.BunDB.DB.ExecContext(ctx, "INSERT INTO compatibility_values VALUES ($1, $2)", 1, "literal ? and $1")
	require.NoError(t, err)
	var row struct{ Value string }
	require.NoError(t, db.Core.NewRaw("SELECT * FROM compatibility_values WHERE id = ?", 1).Scan(ctx, &row))
	require.Equal(t, "literal ? and $1", row.Value, "Bun scans should tolerate unmodeled columns")

	rollback := errors.New("rollback compatibility write")
	err = db.RunInTx(ctx, func(ctx context.Context, op database.Operator) error {
		_, err := op.Core.ExecContext(ctx, "UPDATE compatibility_values SET value = ? WHERE id = ?", "temporary", 1)
		if err != nil {
			return err
		}
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	var value string
	require.NoError(t, db.BunDB.DB.QueryRowContext(ctx, "SELECT value FROM compatibility_values WHERE id = $1", 1).Scan(&value))
	require.Equal(t, row.Value, value, "SQL callers must observe Bun transaction rollback")

	// A SQL session reserves a connection from the same pool exposed to pgx callers.
	conn, err := db.BunDB.DB.Conn(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	pool, ok := db.GetPGXPool()
	require.True(t, ok)
	require.EqualValues(t, 1, pool.Stat().AcquiredConns())
	require.NoError(t, conn.Close())
	require.Zero(t, pool.Stat().AcquiredConns())
	require.NoError(t, db.Close())
	require.Error(t, db.BunDB.PingContext(ctx))
	require.Error(t, pool.Ping(ctx))
}

func TestOpenUsesUnifiedConnection(t *testing.T) {
	config := tests.StartPostgres(t)
	for range 2 {
		connection, err := database.Open(config.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, connection.Close()) })
		var count int
		require.NoError(t, connection.Core.NewRaw("SELECT count(*) FROM agents WHERE builtin").Scan(t.Context(), &count))
		require.Positive(t, count, "Open must still initialize schema and seeds")
		pool, ok := connection.GetPGXPool()
		require.True(t, ok)
		require.NoError(t, database.NewEvidenceStoreWithDB(connection).WithLock(t.Context(), func() error { return nil }))
		var locked bool
		require.NoError(t, pool.QueryRow(t.Context(), "SELECT EXISTS(SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND granted)").Scan(&locked))
		require.False(t, locked, "schema and evidence locks must be released before returning")
		require.NoError(t, connection.Close())
		require.Error(t, pool.Ping(t.Context()))
	}
}

func TestOpenClosesPoolOnSchemaFailure(t *testing.T) {
	config := tests.StartPostgres(t)
	observer, err := database.NewDB(t.Context(), config)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, observer.Close()) })
	// An incompatible existing table makes initialization fail after opening the pool.
	_, err = observer.BunDB.DB.ExecContext(t.Context(), "CREATE TABLE companies (id bigint PRIMARY KEY)")
	require.NoError(t, err)
	connection, err := database.Open(config.DSN + "&application_name=artex_schema_failure")
	if connection != nil {
		t.Cleanup(func() { require.NoError(t, connection.Close()) })
	}
	require.ErrorContains(t, err, "apply schema")
	require.Nil(t, connection)
	require.Eventually(t, func() bool {
		var count int
		err := observer.BunDB.DB.QueryRowContext(t.Context(), "SELECT count(*) FROM pg_stat_activity WHERE application_name = $1", "artex_schema_failure").Scan(&count)
		return err == nil && count == 0
	}, 5*time.Second, 10*time.Millisecond, "failed Open must close all of its PostgreSQL sessions")
}
