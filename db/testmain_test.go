package db

import (
	"database/sql"
	"os"
	"sync"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
)

var legacyTestDatabase struct {
	once sync.Once
	conn *sql.DB
	err  error
}

// Only legacy tests using testDSN acquire the shared PostgreSQL advisory lock.
// Container tests must not read or connect to the application's configured DB.
func lockLegacyTestDatabase(t *testing.T, dsn string) {
	t.Helper()
	legacyTestDatabase.once.Do(func() {
		conn, err := sql.Open("pgx", dsn)
		if err != nil {
			legacyTestDatabase.err = err
			return
		}
		// Session locks must stay on one connection until the suite completes.
		conn.SetMaxOpenConns(1)
		conn.SetMaxIdleConns(1)
		if _, err := conn.Exec(`SELECT pg_advisory_lock(7337741002)`); err != nil {
			_ = conn.Close()
			legacyTestDatabase.err = err
			return
		}
		legacyTestDatabase.conn = conn
	})
	if legacyTestDatabase.err != nil {
		t.Skipf("configured test database unavailable (%v)", legacyTestDatabase.err)
	}
}

func TestMain(m *testing.M) {
	code := m.Run()
	if legacyTestDatabase.conn != nil {
		// Closing the session releases the advisory lock before os.Exit.
		_ = legacyTestDatabase.conn.Close()
	}
	os.Exit(code)
}
