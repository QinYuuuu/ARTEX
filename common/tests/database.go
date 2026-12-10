// Package tests provides isolated database fixtures for store integration tests.
// Production packages must not import it.
package tests

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

// StartPostgres starts a disposable PostgreSQL instance and registers cleanup.
// Its DSN is independent of ARTEX_PG_DSN and the application's config.json.
func StartPostgres(t testing.TB) db.DBConfig {
	t.Helper()
	if testing.Short() {
		t.Skip("PostgreSQL container tests are disabled by -short")
	}
	image := os.Getenv("ARTEX_TEST_POSTGRES_IMAGE")
	if image == "" {
		image = "postgres:15.18"
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	container, err := postgres.Run(ctx, image,
		postgres.WithDatabase("artex_test"),
		postgres.WithUsername("artex_test"),
		postgres.WithPassword("artex_test"),
		postgres.BasicWaitStrategies(),
	)
	if container != nil {
		testcontainers.CleanupContainer(t, container)
	}
	if err != nil {
		t.Fatalf("start PostgreSQL test container: %v", err)
	}
	dsn, err := container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatalf("resolve PostgreSQL test connection: %v", err)
	}
	return db.DBConfig{Dialect: db.DialectPostgres, DSN: dsn}
}

// InitTestDB returns a real, isolated connection with automatic cleanup. Tests
// create only the tables they need; each call owns a separate container.
func InitTestDB(t testing.TB) *db.DB {
	t.Helper()
	config := StartPostgres(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	connection, err := db.NewDB(ctx, config)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	// Cleanup is LIFO: close the connection before terminating its container.
	t.Cleanup(func() {
		if err := connection.Close(); err != nil {
			t.Errorf("close test database: %v", err)
		}
	})
	return connection
}
