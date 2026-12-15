package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/tests/testcontainer"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

type schemaExecFunc func(context.Context, string, ...any) (sql.Result, error)

func (f schemaExecFunc) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return f(ctx, query, args...)
}

func TestApplySchemaRetriesOnlyDeadlocks(t *testing.T) {
	deadlockAttempts := 0
	delays := []time.Duration{}
	err := applySchemaWithRetry(t.Context(), schemaExecFunc(func(context.Context, string, ...any) (sql.Result, error) {
		deadlockAttempts++
		if deadlockAttempts < 3 {
			return nil, &pgconn.PgError{Code: "40P01", Message: "deadlock detected"}
		}
		return nil, nil
	}), func(delay time.Duration) {
		delays = append(delays, delay)
	})
	if err != nil {
		t.Fatal(err)
	}
	if deadlockAttempts != 3 {
		t.Fatalf("schema attempts=%d, want 3", deadlockAttempts)
	}
	if len(delays) != 2 || delays[0] != schemaDeadlockRetryDelays[0] || delays[1] != schemaDeadlockRetryDelays[1] {
		t.Fatalf("schema retry delays=%v", delays)
	}

	nonRetryable := errors.New("permission denied")
	nonRetryableAttempts := 0
	err = applySchemaWithRetry(t.Context(), schemaExecFunc(func(context.Context, string, ...any) (sql.Result, error) {
		nonRetryableAttempts++
		return nil, nonRetryable
	}), func(time.Duration) {
		t.Fatal("non-deadlock error must not be retried")
	})
	if !errors.Is(err, nonRetryable) || nonRetryableAttempts != 1 {
		t.Fatalf("non-retryable result: attempts=%d err=%v", nonRetryableAttempts, err)
	}
}

// initTestDB provides an isolated, schema-initialized database for internal tests.
// The returned DSN lets concurrency tests open additional connections to the same container.
func initTestDB(t testing.TB) (*DB, string) {
	t.Helper()
	dsn := testcontainer.StartPostgres(t)
	d, err := Open(dsn)
	if err != nil {
		t.Fatalf("initialize test database schema: %v", err)
	}
	t.Cleanup(func() {
		if err := d.Close(); err != nil {
			t.Errorf("close test database: %v", err)
		}
	})
	return d, dsn
}

// TestOpenSeed applies schema and verifies seeds in isolated PostgreSQL.
func TestOpenSeed(t *testing.T) {
	d, dsn := initTestDB(t)

	wantAgents := len(builtinAgents)
	var agents int
	if err := d.BunDB.DB.QueryRow(`SELECT count(*) FROM agents WHERE builtin`).Scan(&agents); err != nil {
		t.Fatal(err)
	}
	if agents != wantAgents {
		t.Fatalf("want %d builtin agents, got %d", wantAgents, agents)
	}

	// planner should have at least its seeded catalog vars
	wantPlannerVars := 0
	for _, a := range builtinAgents {
		if a.key == "planner" {
			wantPlannerVars = len(a.vars)
			break
		}
	}
	var plannerVars int
	if err := d.BunDB.DB.QueryRow(`
SELECT count(*) FROM agent_prompt_vars v
JOIN agents a ON a.id = v.agent_id
WHERE a.key = 'planner'`).Scan(&plannerVars); err != nil {
		t.Fatal(err)
	}
	if plannerVars < wantPlannerVars {
		t.Fatalf("want at least %d planner vars, got %d", wantPlannerVars, plannerVars)
	}

	// re-open must be idempotent (no duplicate agents)
	d2, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	if err := d2.BunDB.DB.QueryRow(`SELECT count(*) FROM agents WHERE builtin`).Scan(&agents); err != nil {
		t.Fatal(err)
	}
	if agents != wantAgents {
		t.Fatalf("after re-open want %d agents, got %d", wantAgents, agents)
	}
}

func openSingleConnectionTestDB(t *testing.T, dsn string) (*DB, int) {
	t.Helper()
	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := sqlDB.Exec(`SET statement_timeout='10s'`); err != nil {
		t.Fatal(err)
	}
	var pid int
	if err := sqlDB.QueryRow(`SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	core := bun.NewDB(sqlDB, pgdialect.New(), bun.WithDiscardUnknownColumns())
	return &DB{Operator: Operator{Core: core}, BunDB: core}, pid
}

func waitForBackendBlock(observer *DB, pid int, done <-chan error) error {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-done:
			return fmt.Errorf("operation returned before reaching the expected database lock: %v", err)
		default:
		}
		var blockers int
		if err := observer.BunDB.DB.QueryRow(`SELECT cardinality(pg_blocking_pids($1))`, pid).Scan(&blockers); err != nil {
			return err
		}
		if blockers > 0 {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return fmt.Errorf("backend %d did not block within 5s", pid)
}

func waitForOperationResult(done <-chan error) error {
	select {
	case err := <-done:
		return err
	case <-time.After(12 * time.Second):
		return fmt.Errorf("timed out waiting for concurrent database operation")
	}
}

func TestJsonbClean(t *testing.T) {
	// A marshaled payload carrying a NUL byte (e.g. captured HTTP/tool output).
	b, err := json.Marshal(map[string]string{"body": "ab\x00cd"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `\u0000`) {
		t.Fatalf("precondition: marshaled JSON should contain the NUL escape, got %s", b)
	}

	cleaned := jsonbClean(b)
	if strings.Contains(string(cleaned), `\u0000`) {
		t.Fatalf("jsonbClean left a NUL escape jsonb rejects: %s", cleaned)
	}

	// Result must stay valid JSON with the NUL simply dropped.
	var out map[string]string
	if err := json.Unmarshal(cleaned, &out); err != nil {
		t.Fatalf("cleaned bytes are not valid JSON: %v (%s)", err, cleaned)
	}
	if out["body"] != "abcd" {
		t.Fatalf("expected NUL stripped to \"abcd\", got %q", out["body"])
	}

	// A NUL escape typed literally in source text (doubled backslash) is preserved.
	lit := []byte(`{"body":"\\u0000"}`)
	if got := jsonbClean(lit); string(got) != string(lit) {
		t.Fatalf("literal \\\\u0000 must be untouched, got %s", got)
	}

	// No NUL escape → returned unchanged.
	plain := []byte(`{"body":"hello"}`)
	if got := jsonbClean(plain); string(got) != string(plain) {
		t.Fatalf("plain JSON must be untouched, got %s", got)
	}
}

func TestSeedBuiltinsPreservesEdits(t *testing.T) {
	d, _ := initTestDB(t)
	ctx := t.Context()
	agents := NewAgentStoreWithDB(d)
	worker, err := agents.GetAgentByKey("worker")
	require.NoError(t, err)
	require.NotNil(t, worker)
	require.True(t, worker.InteractiveShell)
	require.Equal(t, 1200, worker.RunSecs)
	pentest, err := agents.GetAgentByKey("pentest")
	require.NoError(t, err)
	require.NotNil(t, pentest)
	require.Zero(t, pentest.RunSecs)
	skills, err := NewVisibilityStoreWithDB(d).AgentSkillNames(ctx, worker.ID)
	require.NoError(t, err)
	require.Contains(t, skills, "api-recon")

	require.NoError(t, agents.SetAgentInteractiveShell("worker", false))
	require.NoError(t, agents.SetAgentRunSeconds("worker", 45))
	_, err = d.Core.NewUpdate().Table("mcp_servers").Set("enabled = true").Where("name = 'browser'").Exec(ctx)
	require.NoError(t, err)
	deleted, err := d.Core.NewDelete().Table("intercept_rules").Where("pattern = ?", deleteEndpointPathPattern).Exec(ctx)
	require.NoError(t, err)
	rows, err := deleted.RowsAffected()
	require.NoError(t, err)
	require.EqualValues(t, 1, rows)

	// Reseeding only needs the supplied Bun executor.
	borrowed := &DB{Operator: d.Operator}
	require.NoError(t, borrowed.seedBuiltins(ctx))
	worker, err = agents.GetAgentByKey("worker")
	require.NoError(t, err)
	require.NotNil(t, worker)
	require.False(t, worker.InteractiveShell)
	require.Equal(t, 45, worker.RunSecs)
	var enabled bool
	require.NoError(t, d.Core.NewSelect().Table("mcp_servers").Column("enabled").Where("name = 'browser'").Scan(ctx, &enabled))
	require.True(t, enabled)
	exists, err := d.Core.NewSelect().Table("intercept_rules").Where("pattern = ?", deleteEndpointPathPattern).Exists(ctx)
	require.NoError(t, err)
	require.False(t, exists)
}
