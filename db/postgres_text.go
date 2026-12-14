package db

import (
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// Preserve PostgreSQL's text rejection instead of allowing Bun's literal
// formatter to silently remove NUL bytes from a saved value.
func postgresTextError(values ...string) error {
	for _, value := range values {
		if strings.IndexByte(value, 0) >= 0 {
			return &pgconn.PgError{Severity: "ERROR", Code: "22021", Message: "invalid byte sequence for encoding \"UTF8\": 0x00"}
		}
	}
	return nil
}
