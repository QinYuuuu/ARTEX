// Package tests provides isolated database fixtures for store integration tests.
// Production packages must not import it.
package tests

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/tests/testcontainer"
	appconfig "github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
)

// StartPostgres starts a disposable PostgreSQL instance and registers cleanup.
// Its DSN is independent of ARTEX_PG_DSN and the application's config.json.
func StartPostgres(t testing.TB) db.DBConfig {
	t.Helper()
	return db.DBConfig{Dialect: db.DialectPostgres, DSN: testcontainer.StartPostgres(t)}
}

// InitTestDB returns an isolated, schema-initialized database for Store tests.
// Schema initialization belongs in this shared fixture rather than in individual
// tests. A separate container per test provides isolation while retaining real
// connections for concurrent queries.
// Neither this helper nor StartPostgres reads application database configuration.
func InitTestDB(t testing.TB) *db.DB {
	t.Helper()
	config := StartPostgres(t)
	connection, err := db.Open(config.DSN)
	if err != nil {
		t.Fatalf("initialize test database schema: %v", err)
	}
	registerDBCleanup(t, connection)
	return connection
}

// InitSharedTestDB exercises the application database lifecycle against a fresh
// container for cross-layer tests that construct components through their public
// entry points. Setenv forbids use in parallel tests (including parallel parents).
// It never replaces an existing shared pool; ordinary Store tests use InitTestDB.
func InitSharedTestDB(t testing.TB) *db.DB {
	t.Helper()
	if db.GetDB() != nil {
		t.Fatal("shared test database is already initialized")
	}
	config := StartPostgres(t)
	t.Setenv("ARTEX_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ARTEX_PG_DSN", config.DSN)
	if err := db.InitDB(&appconfig.Config{Database: appconfig.Database{DSN: config.DSN}}); err != nil {
		t.Fatalf("initialize shared test database: %v", err)
	}
	// Callers register runtime cleanup afterwards, so their users stop before
	// this pool closes and the container terminates.
	t.Cleanup(func() {
		if err := db.CloseDB(); err != nil {
			t.Errorf("close shared test database: %v", err)
		}
	})
	if err := db.MigrateDB(t.Context()); err != nil {
		t.Fatalf("migrate shared test database: %v", err)
	}
	return db.GetDB()
}

// InitRawTestDB returns an isolated connection without application tables or
// seeds. Connection-layer tests create only the tables they need.
func InitRawTestDB(t testing.TB) *db.DB {
	t.Helper()
	config := StartPostgres(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	connection, err := db.NewDB(ctx, config)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	registerDBCleanup(t, connection)
	return connection
}

func registerDBCleanup(t testing.TB, connection *db.DB) {
	t.Helper()
	// Cleanup is LIFO: close the connection before terminating its container.
	t.Cleanup(func() {
		if err := connection.Close(); err != nil {
			t.Errorf("close test database: %v", err)
		}
	})
}
