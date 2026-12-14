package db

import (
	"context"
	"time"

	"github.com/uptrace/bun"
)

// LLMStore owns model management persistence. Profile deletion retains the
// existing reference locks and transaction; all operations use the owner's pool.
type LLMStore interface {
	ListProfiles() ([]*LLMProfile, error)
	ProfileByID(id int64) (*LLMProfile, error)
	ActiveProfile() (*LLMProfile, error)
	SaveProfile(p *LLMProfile) (int64, error)
	SetActiveProfile(id int64) error
	DeleteProfileContext(ctx context.Context, id int64) error
	LLMRetryPolicy() LLMRetryPolicy
	SetLLMRetryPolicy(p LLMRetryPolicy) error
	InsertLLMRecord(*LLMRecord) error
	InsertLLMUsage(*LLMUsage) error
	ListLLMRecords(model, session, task string, page, size int) ([]LLMRecord, int, error)
	LLMTasks() ([]LLMTask, error)
	DeleteLLMRecords(task string) (int64, error)
	GetLLMRecord(id int64) (*LLMRecord, error)
	TokenByModel(task string) ([]ModelTokenStat, error)
}

type llmStore struct{ db *DB }

// NewLLMStore borrows the initialized shared connection.
func NewLLMStore() LLMStore { return GetDB().LLM() }

func (d *DB) LLM() LLMStore {
	if d == nil {
		return nil
	}
	return &llmStore{db: d}
}

func (s *llmStore) ListProfiles() ([]*LLMProfile, error) { return s.db.ListProfiles() }

func (s *llmStore) ProfileByID(id int64) (*LLMProfile, error) { return s.db.ProfileByID(id) }

func (s *llmStore) ActiveProfile() (*LLMProfile, error) { return s.db.ActiveProfile() }

func (s *llmStore) SaveProfile(p *LLMProfile) (int64, error) { return s.db.SaveProfile(p) }

func (s *llmStore) SetActiveProfile(id int64) error { return s.db.SetActiveProfile(id) }

func (s *llmStore) DeleteProfileContext(ctx context.Context, id int64) error {
	return s.db.DeleteProfileContext(ctx, id)
}

func (s *llmStore) LLMRetryPolicy() LLMRetryPolicy { return s.db.LLMRetryPolicy() }

func (s *llmStore) SetLLMRetryPolicy(p LLMRetryPolicy) error { return s.db.SetLLMRetryPolicy(p) }

// LLMRecord is one recorded LLM API call (request + response).
type LLMRecord struct {
	ID           int64     `json:"id"`
	Ts           time.Time `json:"ts"`
	Model        string    `json:"model"`
	ProfileName  string    `json:"profile_name" bun:",nullzero"`
	SessionID    string    `json:"session_id"`
	TaskID       string    `json:"task_id" bun:",nullzero"`
	Worker       string    `json:"worker" bun:",nullzero"`
	LatencyMs    int       `json:"latency_ms"`
	InputTokens  int       `json:"input_tokens"`
	OutputTokens int       `json:"output_tokens"`
	CacheRead    int       `json:"cache_read"`
	CacheWrite   int       `json:"cache_write"`
	Status       string    `json:"status"`
	Error        string    `json:"error,omitempty" bun:",nullzero"`
	RequestBody  string    `json:"request_body,omitempty" bun:",nullzero"`
	ResponseBody string    `json:"response_body,omitempty" bun:",nullzero"`
	// RawRequest / RawResponse are the untouched HTTP bodies exchanged with the
	// provider — the request as buildBody() sent it (full tool schemas included)
	// and the raw SSE frames. RequestBody/ResponseBody above are the normalized
	// view, which drops tool schemas and tool_use blocks entirely. Empty for
	// records written before this was added, or when the call never reached HTTP.
	RawRequest  string `json:"raw_request,omitempty" bun:",nullzero"`
	RawResponse string `json:"raw_response,omitempty" bun:",nullzero"`
}

const llmRecordsSchema = `
CREATE TABLE IF NOT EXISTS llm_records (
    id            BIGSERIAL PRIMARY KEY,
    ts            TIMESTAMPTZ DEFAULT now(),
    model         TEXT,
    profile_name  TEXT,
    session_id    TEXT,
    task_id       TEXT,
    worker        TEXT,
    latency_ms    INTEGER,
    input_tokens  INTEGER,
    output_tokens INTEGER,
    cache_read    INTEGER,
    cache_write   INTEGER,
    status        TEXT,
    error         TEXT,
    request_body  TEXT,
    response_body TEXT,
    raw_request   TEXT,
    raw_response  TEXT
);
CREATE INDEX IF NOT EXISTS idx_llm_records_ts ON llm_records(ts);
CREATE INDEX IF NOT EXISTS idx_llm_records_session ON llm_records(session_id);
`

// llmRecordsMigrate adds new columns to existing tables.
const llmRecordsMigrate = `
ALTER TABLE llm_records ADD COLUMN IF NOT EXISTS task_id TEXT;
ALTER TABLE llm_records ADD COLUMN IF NOT EXISTS worker TEXT;
ALTER TABLE llm_records ADD COLUMN IF NOT EXISTS profile_name TEXT;
ALTER TABLE llm_records ADD COLUMN IF NOT EXISTS raw_request TEXT;
ALTER TABLE llm_records ADD COLUMN IF NOT EXISTS raw_response TEXT;
`

// EnsureLLMRecordsTable creates the llm_records table if it does not exist.
func (d *DB) EnsureLLMRecordsTable() error {
	return d.ensureLLMTables(llmRecordsSchema, llmRecordsMigrate)
}

// Serialize optional LLM schema upgrades with startup and archive operations.
// Keep the lock, DDL and any migration on the same connection until commit.
func (d *DB) ensureLLMTables(statements ...string) error {
	return d.Core.RunInTx(context.Background(), nil, func(ctx context.Context, tx bun.Tx) error {
		if err := coordinateWithSchemaMigration(ctx, tx); err != nil {
			return err
		}
		for _, stmt := range statements {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
		return nil
	})
}

// InsertLLMRecord lets PostgreSQL assign the id and timestamp. Empty optional
// fields use SQL NULL, while model, session and status preserve empty strings.
func (s *llmStore) InsertLLMRecord(r *LLMRecord) error {
	if err := postgresTextError(r.Model, r.ProfileName, r.SessionID, r.TaskID, r.Worker, r.Status,
		r.Error, r.RequestBody, r.ResponseBody, r.RawRequest, r.RawResponse); err != nil {
		return err
	}
	_, err := s.db.Core.NewInsert().Model(r).ModelTableExpr("llm_records").
		ExcludeColumn("id", "ts").Returning("NULL").Exec(context.Background())
	return err
}

// ListLLMRecords counts the same filtered rows before selecting the page.
// Only the detail query reads the four potentially large body columns.
func (s *llmStore) ListLLMRecords(model, session, task string, page, size int) ([]LLMRecord, int, error) {
	if size <= 0 {
		size = 50
	}
	ctx := context.Background()
	out := []LLMRecord{}
	q := s.db.Core.NewSelect().Model(&out).Err(postgresTextError(model, session, task))
	if model != "" {
		q.Where("model = ?", model)
	}
	if session != "" {
		q.Where("session_id ILIKE ?", "%"+session+"%")
	}
	if task != "" {
		q.Where("COALESCE(task_id,'') = ?", task)
	}
	total, err := q.Count(ctx)
	if err != nil {
		return nil, 0, err
	}
	// Bun's Limit and Offset narrow to int32.
	err = q.ExcludeColumn("request_body", "response_body", "raw_request", "raw_response").
		OrderExpr("id DESC LIMIT ? OFFSET ?", size, int64(max(page, 0))*int64(size)).Scan(ctx)
	if err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// ModelTokenStat is one model's aggregated token usage for a task, summed from the
// llm_usage metering ledger (see db/llm_usage.go). Calls is the number of LLM calls
// that hit this model.
type ModelTokenStat struct {
	Model            string `json:"model"`
	Calls            int    `json:"calls"`
	InputTokens      int    `json:"input_tokens"`
	OutputTokens     int    `json:"output_tokens"`
	CacheReadTokens  int    `json:"cache_read_tokens"`
	CacheWriteTokens int    `json:"cache_write_tokens"`
}

// LLMTask is one distinct task with its LLM-record count.
type LLMTask struct {
	TaskID string `json:"task_id"`
	Count  int    `json:"count"`
}

// LLMTasks returns distinct non-empty task_ids with record counts, most recent
// first — powers the LLM-records page's task picker.
func (s *llmStore) LLMTasks() ([]LLMTask, error) {
	var out []LLMTask
	err := s.db.Core.NewSelect().Table("llm_records").Column("task_id").ColumnExpr("COUNT(*) AS count").
		Where("COALESCE(task_id,'') <> ''").Group("task_id").OrderExpr("MAX(id) DESC").
		Scan(context.Background(), &out)
	return out, err
}

// The records page, task deletion and archive compaction use the same exact
// task match. The caller supplies a query bound to its current executor.
func deleteLLMRecordsForTask(q *bun.DeleteQuery, task string) *bun.DeleteQuery {
	return q.Table("llm_records").Where("COALESCE(task_id, '') = ?", task).Err(postgresTextError(task))
}

func (s *llmStore) DeleteLLMRecords(task string) (int64, error) {
	res, err := deleteLLMRecordsForTask(s.db.Core.NewDelete(), task).Exec(context.Background())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *llmStore) GetLLMRecord(id int64) (*LLMRecord, error) {
	var r LLMRecord
	if err := s.db.Core.NewSelect().Model(&r).Where("id = ?", id).Scan(context.Background()); err != nil {
		return nil, err
	}
	return &r, nil
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
