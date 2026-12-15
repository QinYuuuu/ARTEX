package db

import (
	"context"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/uptrace/bun"
)

// LLMUsage is one lightweight LLM-call metering row — the always-on usage ledger,
// distinct from llm_records (which stores full request/response bodies and is a
// gated debug feature). One row per completion call, written on both success and
// error, so token accounting is complete even for interrupted/failed runs. Carries
// only the dimensions needed to slice token spend (model / profile / task / agent),
// never any prompt or response content.
type LLMUsage struct {
	TaskID        string `json:"task_id"`        // task registry id (matches llm_records.task_id)
	ExplorationID int64  `json:"exploration_id"` // exploration id parsed from the session (0 = unknown/non-task)
	Worker        string `json:"worker"`         // agent lane: worker / planner / mainagent / goals
	Model         string `json:"model"`
	ProfileName   string `json:"profile_name"`
	LatencyMs     int    `json:"latency_ms"`
	InputTokens   int    `json:"input_tokens"`
	OutputTokens  int    `json:"output_tokens"`
	CacheRead     int    `json:"cache_read"`
	CacheWrite    int    `json:"cache_write"`
	Status        string `json:"status"` // ok | error
}

const llmUsageSchema = `
CREATE TABLE IF NOT EXISTS llm_usage (
    id             BIGSERIAL PRIMARY KEY,
    ts             TIMESTAMPTZ NOT NULL DEFAULT now(),
    task_id        TEXT,
    exploration_id BIGINT,
    worker         TEXT,
    model          TEXT,
    profile_name   TEXT,
    latency_ms     INTEGER,
    input_tokens   INTEGER NOT NULL DEFAULT 0,
    output_tokens  INTEGER NOT NULL DEFAULT 0,
    cache_read     INTEGER NOT NULL DEFAULT 0,
    cache_write    INTEGER NOT NULL DEFAULT 0,
    status         TEXT
);
CREATE INDEX IF NOT EXISTS idx_llm_usage_task  ON llm_usage(task_id);
CREATE INDEX IF NOT EXISTS idx_llm_usage_model ON llm_usage(task_id, model);
CREATE INDEX IF NOT EXISTS idx_llm_usage_exp   ON llm_usage(exploration_id);
`

// EnsureLLMUsageTable creates the llm_usage metering table if it does not exist.
func (s *llmStore) EnsureLLMUsageTable() error {
	return s.ensureLLMTables(llmUsageSchema)
}

func (s *llmStore) InsertLLMUsage(u *LLMUsage) error {
	if err := postgresTextError(u.TaskID, u.Worker, u.Model, u.ProfileName, u.Status); err != nil {
		return err
	}
	values := map[string]any{
		"task_id": nullIfEmpty(u.TaskID), "exploration_id": nullIfZero(u.ExplorationID),
		"worker": nullIfEmpty(u.Worker), "model": nullIfEmpty(u.Model), "profile_name": nullIfEmpty(u.ProfileName),
		"latency_ms": u.LatencyMs, "input_tokens": u.InputTokens, "output_tokens": u.OutputTokens,
		"cache_read": u.CacheRead, "cache_write": u.CacheWrite, "status": u.Status,
	}
	_, err := s.db.Core.NewInsert().Table("llm_usage").Model(&values).Exec(context.Background())
	return err
}

// These projections accept a scoped query so archive reads stay on their
// snapshot transaction. Daily charts bucket calls by UTC, not task creation.
const (
	usageTokens    = "COALESCE(SUM(input_tokens),0) AS input_tokens, COALESCE(SUM(output_tokens),0) AS output_tokens"
	usageCacheRead = "COALESCE(SUM(cache_read),0) AS cache_read_tokens"
	usageDate      = "to_char(ts AT TIME ZONE 'UTC', 'YYYY-MM-DD') AS date"
	usageOrder     = "SUM(input_tokens) + SUM(output_tokens) DESC"
)

func usageTotals(q *bun.SelectQuery) *bun.SelectQuery {
	return q.ColumnExpr("COUNT(*) AS calls").ColumnExpr(usageTokens).ColumnExpr(usageCacheRead).
		ColumnExpr("COALESCE(SUM(cache_write),0) AS cache_write_tokens")
}

func usageProfiles(q *bun.SelectQuery) *bun.SelectQuery {
	return usageTotals(q).ColumnExpr("COALESCE(profile_name,'') AS profile_name").
		Group("profile_name").OrderExpr(usageOrder)
}

func usageDays(q *bun.SelectQuery) *bun.SelectQuery {
	return q.ColumnExpr("COALESCE(profile_name,'') AS profile_name").ColumnExpr(usageDate).
		ColumnExpr(usageTokens).ColumnExpr(usageCacheRead).Group("profile_name", "date").Order("date")
}

// TokenByModel includes failed and interrupted calls, independent of recording.
func (s *llmStore) TokenByModel(taskID string) ([]ModelTokenStat, error) {
	out := []ModelTokenStat{}
	q := s.db.Core.NewSelect().Table("llm_usage").Where("COALESCE(task_id,'') = ?", taskID).
		Err(postgresTextError(taskID))
	err := usageTotals(q).ColumnExpr("COALESCE(NULLIF(model,''),'(unknown)') AS model").
		Group("model").OrderExpr(usageOrder+", model").Scan(context.Background(), &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

type ProfileUsage = dto.ProfileUsage
type ProfileDayUsage = dto.ProfileDayUsage

func (s *statisticsStoreImpl) UsageByProfile() ([]ProfileUsage, error) {
	if err := s.initialized(); err != nil {
		return nil, err
	}
	out := []ProfileUsage{}
	err := usageProfiles(s.db.Core.NewSelect().Table("llm_usage")).
		ColumnExpr("COUNT(DISTINCT task_id) AS tasks").Scan(context.Background(), &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *statisticsStoreImpl) UsageDaily(days int) ([]ProfileDayUsage, error) {
	if err := s.initialized(); err != nil {
		return nil, err
	}
	if days <= 0 {
		days = 365
	}
	out := []ProfileDayUsage{}
	err := usageDays(s.db.Core.NewSelect().Table("llm_usage")).
		Where("ts >= now() - (? * interval '1 day')", days).Scan(context.Background(), &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// JudgeDayUsage is one UTC-day token bucket for the intercept fallback judge,
// for the config page's recent-spend sparkline.
type JudgeDayUsage struct {
	Date         string `json:"date"` // YYYY-MM-DD (UTC)
	Calls        int    `json:"calls"`
	InputTokens  int    `json:"input_tokens"`
	OutputTokens int    `json:"output_tokens"`
}

// JudgeUsage is the cumulative token spend of the intercept fallback judge
// (worker='judge' rows in the always-on ledger), plus a recent daily series.
type JudgeUsage struct {
	Calls            int             `json:"calls"`
	InputTokens      int             `json:"input_tokens"`
	OutputTokens     int             `json:"output_tokens"`
	CacheReadTokens  int             `json:"cache_read_tokens"`
	CacheWriteTokens int             `json:"cache_write_tokens"`
	Daily            []JudgeDayUsage `json:"daily"`
}

// JudgeUsageStats returns the fallback judge's all-time token totals and a
// per-day series over the past `days` days (default 30). Sourced from the
// always-on llm_usage ledger, so it is accurate across pool rotation and
// interrupted/failed judge calls. days only bounds the daily series; totals are
// all-time.
func (s *interceptStore) JudgeUsageStats(days int) (JudgeUsage, error) {
	if days <= 0 {
		days = 30
	}
	ctx := context.Background()
	judge := func() *bun.SelectQuery {
		return s.db.Core.NewSelect().Table("llm_usage").Where("worker = 'judge'")
	}
	var u JudgeUsage
	if err := usageTotals(judge()).Scan(ctx, &u); err != nil {
		return JudgeUsage{}, err
	}
	u.Daily = []JudgeDayUsage{}
	err := judge().ColumnExpr(usageDate).ColumnExpr("COUNT(*) AS calls").ColumnExpr(usageTokens).
		Where("ts >= now() - (? * interval '1 day')", days).
		Group("date").Order("date").Scan(ctx, &u.Daily)
	if err != nil {
		return JudgeUsage{}, err
	}
	return u, nil
}

// ParseExpID turns the exploration-id segment parsed from a session string into an
// int64 (0 when empty/non-numeric, e.g. chat sessions keyed by conversation id).
func ParseExpID(s string) int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}
