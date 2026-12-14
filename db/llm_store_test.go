package db

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLLMStoreProfileAndRecordContracts(t *testing.T) {
	d, _ := initTestDB(t)
	store := NewLLMStoreWithDB(d)
	first := &LLMProfile{Name: "first", Format: "openai", Model: "local", APIKey: "secret-1234", Streaming: true,
		Retry: RetryOverride{Connect: RetryRule{Attempts: 999}}}
	id, err := store.SaveProfile(first)
	require.NoError(t, err)
	got, err := store.ProfileByID(id)
	require.NoError(t, err)
	require.Equal(t, "secret-1234", got.APIKey)
	require.Equal(t, 20, got.Retry.Connect.Attempts)
	got.APIKey = ""
	got.Streaming = false
	got.MaxTokens = 4096
	got.MaxTokensField = "max_completion_tokens"
	_, err = store.SaveProfile(got)
	require.NoError(t, err)
	got, err = store.ProfileByID(id)
	require.NoError(t, err)
	require.Equal(t, "secret-1234", got.APIKey)
	require.False(t, got.Streaming)
	require.Equal(t, 4096, got.MaxTokens)
	profiles, err := store.ListProfiles()
	require.NoError(t, err)
	require.Len(t, profiles, 1)
	require.Empty(t, profiles[0].APIKey)
	require.Equal(t, "…1234", profiles[0].APIKeyHint)
	require.NoError(t, store.SetActiveProfile(id))
	require.ErrorIs(t, store.DeleteProfileContext(t.Context(), id), ErrActiveLLMProfileDelete)
	other, err := store.SaveProfile(&LLMProfile{Name: "other", Format: "openai", Model: "other", APIKey: "k"})
	require.NoError(t, err)
	require.NoError(t, store.SetActiveProfile(other))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, store.DeleteProfileContext(ctx, id), context.Canceled)
	require.NoError(t, store.DeleteProfileContext(t.Context(), id))
	require.ErrorIs(t, store.DeleteProfileContext(t.Context(), id), ErrLLMProfileNotFound)

	policy := LLMRetryPolicy{Stream: RetryRule{Attempts: 88, IntervalMS: -1}, Breaker: RetryRule{Attempts: 4}}
	require.NoError(t, store.SetLLMRetryPolicy(policy))
	require.Equal(t, policy.Clamped(), store.LLMRetryPolicy())
	require.NoError(t, d.EnsureLLMRecordsTable())
	require.NoError(t, d.EnsureLLMUsageTable())
	tasks, err := store.LLMTasks()
	require.NoError(t, err)
	require.Nil(t, tasks)
	rows, total, err := store.ListLLMRecords("", "", "", 0, 50)
	require.NoError(t, err)
	require.NotNil(t, rows)
	require.Zero(t, total)
	for _, task := range []string{"7", "70", ""} {
		require.NoError(t, store.InsertLLMRecord(&LLMRecord{Model: "local", TaskID: task, SessionID: "conversation-1", Status: "ok",
			RequestBody: "request", ResponseBody: "response", RawRequest: "raw-request", RawResponse: "raw-response"}))
	}
	rows, total, err = store.ListLLMRecords("local", "versation", "7", -1, 0)
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, rows, 1)
	require.Empty(t, rows[0].RequestBody)
	require.Empty(t, rows[0].RawRequest)
	record, err := store.GetLLMRecord(rows[0].ID)
	require.NoError(t, err)
	require.Equal(t, "raw-request", record.RawRequest)
	require.Equal(t, "raw-response", record.RawResponse)
	tasks, err = store.LLMTasks()
	require.NoError(t, err)
	require.Len(t, tasks, 2)
	deleted, err := store.DeleteLLMRecords("7")
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)
	rows, total, err = store.ListLLMRecords("", "", "70", 0, 50)
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, rows, 1)
	models, err := store.TokenByModel("7")
	require.NoError(t, err)
	require.NotNil(t, models)
	require.Empty(t, models)
}

// Exercise the pre-upgrade table shape in an isolated PostgreSQL transaction.
func TestLLMRecordsMigrateAddsRawColumnsToOldTable(t *testing.T) {
	d, _ := initTestDB(t)
	if err := d.EnsureLLMRecordsTable(); err != nil {
		t.Fatalf("ensure: %v", err)
	}

	tx, err := d.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback() //nolint:errcheck // the test never commits

	// Roll the table back to how a pre-upgrade install looks.
	if _, err := tx.Exec(`ALTER TABLE llm_records DROP COLUMN IF EXISTS raw_request, DROP COLUMN IF EXISTS raw_response`); err != nil {
		t.Fatalf("simulate old table: %v", err)
	}
	if _, err := tx.Exec(llmRecordsMigrate); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	for _, col := range []string{"raw_request", "raw_response"} {
		var n int
		if err := tx.QueryRow(
			`SELECT count(*) FROM information_schema.columns
			 WHERE table_name='llm_records' AND column_name=$1`, col).Scan(&n); err != nil {
			t.Fatalf("inspect %s: %v", col, err)
		}
		if n != 1 {
			t.Errorf("column %s missing after migrate", col)
		}
	}

	// Re-running must stay a no-op (the migration runs on every startup).
	if _, err := tx.Exec(llmRecordsMigrate); err != nil {
		t.Fatalf("migrate is not idempotent: %v", err)
	}

	// An insert carrying raw bodies must round-trip through the migrated table.
	var got string
	if err := tx.QueryRow(
		`INSERT INTO llm_records(model, raw_request, raw_response) VALUES ('m','{"a":1}','data: x')
		 RETURNING raw_response`).Scan(&got); err != nil {
		t.Fatalf("insert into migrated table: %v", err)
	}
	if got != "data: x" {
		t.Errorf("raw_response=%q want %q", got, "data: x")
	}
}

func TestLLMRecordsPaginationAndNulls(t *testing.T) {
	d, _ := initTestDB(t)
	pg := &DB{Operator: d.Operator}
	require.NoError(t, pg.EnsureLLMRecordsTable())
	store := NewLLMStoreWithDB(pg)
	require.NoError(t, store.InsertLLMRecord(&LLMRecord{}))
	var empty bool
	require.NoError(t, d.QueryRow(`SELECT task_id IS NULL AND worker IS NULL AND profile_name IS NULL
        AND error IS NULL AND request_body IS NULL AND response_body IS NULL AND raw_request IS NULL AND raw_response IS NULL
        AND model='' AND session_id='' AND status='' FROM llm_records`).Scan(&empty))
	require.True(t, empty)
	_, err := d.Exec("INSERT INTO llm_records DEFAULT VALUES")
	require.NoError(t, err)
	records, total, err := store.ListLLMRecords("", "", "", 0, 10)
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Len(t, records, 2)
	for _, record := range records {
		require.Equal(t, LLMRecord{ID: record.ID, Ts: record.Ts}, record)
	}
	n, err := store.DeleteLLMRecords("")
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	_, err = store.GetLLMRecord(records[0].ID)
	require.ErrorIs(t, err, sql.ErrNoRows)
	rec := LLMRecord{Model: "m'1", TaskID: "7", SessionID: "Abc", ProfileName: "profile", Worker: "main", LatencyMs: 17,
		InputTokens: 10, OutputTokens: 11, CacheRead: 3, CacheWrite: 4, Status: "error", Error: "message",
		RequestBody: "req", ResponseBody: "resp", RawRequest: "raw req", RawResponse: "raw resp"}
	require.NoError(t, store.InsertLLMRecord(&rec))
	require.Zero(t, rec.ID)
	require.Zero(t, rec.Ts)
	for _, r := range []LLMRecord{
		{Model: "m'1", TaskID: "70", SessionID: "abc"},
		{Model: "m'1", TaskID: "7", SessionID: "other"},
		{Model: "m'1", TaskID: "7", SessionID: "ABC-2"},
		{Model: "other", TaskID: "7", SessionID: "abc"},
	} {
		require.NoError(t, store.InsertLLMRecord(&r))
	}
	records, total, err = store.ListLLMRecords("m'1", "bc", "7", 1, 1)
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Len(t, records, 1)
	rec.ID, rec.Ts = records[0].ID, records[0].Ts
	detail, err := store.GetLLMRecord(rec.ID)
	require.NoError(t, err)
	require.Equal(t, rec, *detail)
	rec.RequestBody, rec.ResponseBody, rec.RawRequest, rec.RawResponse = "", "", "", ""
	require.Equal(t, rec, records[0])
	records, total, err = store.ListLLMRecords("", "", "", 1<<30, 4)
	require.NoError(t, err)
	require.Equal(t, 5, total)
	require.Equal(t, []LLMRecord{}, records)
	tasks, err := store.LLMTasks()
	require.NoError(t, err)
	require.Equal(t, []LLMTask{{TaskID: "7", Count: 4}, {TaskID: "70", Count: 1}}, tasks)
	require.Error(t, store.InsertLLMRecord(&LLMRecord{RawResponse: "bad\x00data"}))
	_, err = store.DeleteLLMRecords("7\x00")
	require.Error(t, err)
}
