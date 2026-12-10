// Package tests provides isolated database fixtures for store integration tests.
// Production packages must not import it.
package tests

import (
	"context"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/tests/testcontainer"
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
