// Package migrations embeds the versioned SQLite migrations for the traffic index.
package migrations

import (
	"context"
	"embed"
	"fmt"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/migrate"
)

//go:embed *.sql
var migrationDir embed.FS

var Migrations = migrate.NewMigrations()

func init() {
	if err := Migrations.Discover(migrationDir); err != nil {
		panic(fmt.Errorf("discover SQLite migrations: %w", err))
	}
}

func NewMigrator(db *bun.DB) *migrate.Migrator {
	return migrate.NewMigrator(db, Migrations, migrate.WithMarkAppliedOnSuccess(true))
}

// Migrate initializes the migration history and applies pending migrations.
func Migrate(ctx context.Context, db *bun.DB) error {
	migrator := NewMigrator(db)
	if err := migrator.Init(ctx); err != nil {
		return fmt.Errorf("initialize migration history: %w", err)
	}
	_, err := migrator.Migrate(ctx)
	return err
}
