// Package testcontainer provides database containers without application dependencies.
package testcontainer

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

// StartPostgres starts a disposable PostgreSQL instance and registers cleanup.
// Its DSN is independent of ARTEX_PG_DSN and the application's config.json.
func StartPostgres(t testing.TB) string {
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
	return dsn
}
