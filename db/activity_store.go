package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/uptrace/bun"
)

// ExplorationActivityStore reads and writes activity for one exploration.
type ExplorationActivityStore interface {
	ID() int64
	ActivityTraceWithSources(nodeID int64, limit int) ([]Activity, error)
	ActivityListWithSources(nodeID, sinceID int64, limit int) ([]Activity, int64, error)
	ActivityDetailWithSources(id int64) (string, error)
	ActivityTraceSearchWithSources(nodeID int64, q string, limit int) ([]Activity, error)
	ActivityTraceSearchAllWithSources(excludeNodeID int64, q string, limit int) ([]Activity, error)
	ActivityByIDsWithSources(ids []int64) ([]Activity, error)

	AppendActivity(a Activity) (int64, error)
	ActivityList(nodeID *int64, sinceID int64, limit int) ([]Activity, int64, error)
	ActivityListForTerminalIntent(nodeID, sinceID int64, limit int) ([]Activity, int64, error)
	ActivityPage(f ActivitySessionFilter, before int64, limit int) ([]Activity, bool, error)
	ActivityPageForTerminalIntent(nodeID, before int64, limit int) ([]Activity, bool, error)
	ActivityMaxID() (int64, error)
	ActivityDetail(id int64) (string, error)
	ActivityTrace(nodeID int64, limit int) ([]Activity, error)
	ActivityTraceForTerminalIntent(nodeID int64, limit int) ([]Activity, error)
	ActivityTraceSearch(nodeID *int64, q string, limit int) ([]Activity, error)
	ActivityTraceSearchForTerminalIntent(nodeID int64, q string, limit int) ([]Activity, error)
	ActivityTraceSearchTerminalIntents(q string, limit int) ([]Activity, error)
	ActivityTraceSearchExcluding(excludeNodeID int64, q string, limit int) ([]Activity, error)
	ActivityByIDs(ids []int64) ([]Activity, error)
	ActivityByIDsForTerminalIntents(ids []int64) ([]Activity, error)

	TokenTotal() (TokenUsage, error)
	TokenStatsByWorker() ([]TokenUsage, error)
	TokenStatsBySession() ([]SessionTokenUsage, error)
}

type explorationActivityStore struct{ explorationScope }

// NewExplorationActivityStore uses the initialized shared pool.
func NewExplorationActivityStore(id int64) ExplorationActivityStore {
	return GetDB().ExplorationActivities(id)
}

func (d *DB) ExplorationActivities(id int64) ExplorationActivityStore {
	if d == nil {
		return nil
	}
	return &explorationActivityStore{explorationScope{db: d, expID: id}}
}

func (s *explorationActivityStore) ID() int64 { return s.expID }

// Activity is one worker execution step (= old task_activity).
type Activity struct {
	ID        int64           `json:"id"`
	NodeID    *int64          `json:"node_id,omitempty"`
	Worker    string          `json:"worker,omitempty"`
	Kind      string          `json:"kind,omitempty"`
	Tool      string          `json:"tool,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	IsError   bool            `json:"is_error"`
	Summary   string          `json:"summary,omitempty"`
	Detail    string          `json:"-"` // full blob; lazy-loaded, omitted from list payloads
	Metadata  json.RawMessage `json:"metadata,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
	// Token usage — set only on the terminal kind='result' record; nil elsewhere.
	InputTokens      *int  `json:"input_tokens,omitempty"`
	OutputTokens     *int  `json:"output_tokens,omitempty"`
	CacheReadTokens  *int  `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens *int  `json:"cache_write_tokens,omitempty"`
	SourceTaskID     int64 `json:"source_task_id,omitempty"`
	Inherited        bool  `json:"inherited,omitempty"`
	// MainSeg is the main-agent conversation segment (nil for non-mainagent rows;
	// nil/0 == the original session). Lets the UI route a mainagent row to its segment.
	MainSeg *int `json:"main_seg,omitempty"`
}

// TokenUsage is a per-worker token aggregate (TokenStatsByWorker).
type TokenUsage struct {
	Worker           string `json:"worker"`
	InputTokens      int    `json:"input_tokens"`
	OutputTokens     int    `json:"output_tokens"`
	CacheReadTokens  int    `json:"cache_read_tokens"`
	CacheWriteTokens int    `json:"cache_write_tokens"`
}

// SessionTokenUsage is the authoritative completed-run total for one task UI
// session. Worker sessions are keyed by intent rather than the reusable work#N
// executor name, so retries and reassignment remain attached to the same row.
type SessionTokenUsage struct {
	Session          string `json:"session"`
	InputTokens      int    `json:"input_tokens"`
	OutputTokens     int    `json:"output_tokens"`
	CacheReadTokens  int    `json:"cache_read_tokens"`
	CacheWriteTokens int    `json:"cache_write_tokens"`
}

// AppendActivity records one worker step and returns its id.
func (s *explorationActivityStore) AppendActivity(a Activity) (int64, error) {
	q := activityInsert(s.db.Core, s.expID, a)
	var id int64
	err := q.Returning("id").Scan(context.Background(), &id)
	return id, err
}

func activityInsert(core bun.IDB, expID int64, a Activity) *bun.InsertQuery {
	q := core.NewInsert().Table("activity")
	metadata := string(a.Metadata)
	if metadata == "" {
		metadata = "{}"
	}
	if err := postgresTextError(metadata); err != nil {
		return q.Err(err)
	}
	values := map[string]any{
		"exploration_id":     expID,
		"node_id":            a.NodeID,
		"worker":             bun.NullZero(utf8Clean(a.Worker)),
		"kind":               bun.NullZero(utf8Clean(a.Kind)),
		"tool":               bun.NullZero(utf8Clean(a.Tool)),
		"tool_use_id":        bun.NullZero(utf8Clean(a.ToolUseID)),
		"is_error":           a.IsError,
		"summary":            bun.NullZero(utf8Clean(a.Summary)),
		"detail":             bun.NullZero(utf8Clean(a.Detail)),
		"metadata":           metadata,
		"input_tokens":       a.InputTokens,
		"output_tokens":      a.OutputTokens,
		"cache_read_tokens":  a.CacheReadTokens,
		"cache_write_tokens": a.CacheWriteTokens,
		"main_seg":           a.MainSeg,
	}
	return q.Model(&values)
}

func (s *explorationActivityStore) activities() *bun.SelectQuery {
	return s.db.Core.NewSelect().TableExpr("activity AS a").Where("a.exploration_id = ?", s.expID)
}

// Keep the ownership and state predicates in the query that reads inherited rows.
// A source intent can be reopened at any time.
func (s *explorationActivityStore) terminalActivities() *bun.SelectQuery {
	return s.activities().Join("JOIN exploration_nodes AS n ON n.id = a.node_id AND n.exploration_id = a.exploration_id").
		Where("n.kind = 'intent'").Where("n.state IN ('done','blocked','exhausted','stopped')").
		Where("a.kind NOT IN ('thinking','usage')")
}

// Metadata and main-session segments are local only.
func activitySummary(q *bun.SelectQuery) *bun.SelectQuery {
	return q.Column("a.id", "a.node_id", "a.worker", "a.kind", "a.tool", "a.tool_use_id", "a.is_error", "a.summary",
		"a.created_at", "a.input_tokens", "a.output_tokens", "a.cache_read_tokens", "a.cache_write_tokens")
}

func (s *explorationActivityStore) localHistory() *bun.SelectQuery {
	return activitySummary(s.activities()).Column("a.metadata", "a.main_seg")
}

func (s *explorationActivityStore) terminalHistory(nodeID int64) *bun.SelectQuery {
	return activitySummary(s.terminalActivities()).Where("a.node_id = ?", nodeID)
}

func readActivities(q *bun.SelectQuery) ([]Activity, error) {
	out := []Activity{}
	if err := q.Scan(context.Background(), &out); err != nil {
		return nil, err
	}
	return out, nil
}

func activitySince(q *bun.SelectQuery, sinceID int64, limit int) ([]Activity, int64, error) {
	if limit <= 0 {
		limit = 300
	}
	rows, err := readActivities(q.Where("a.id > ?", sinceID).Order("a.id").Limit(limit))
	if len(rows) == 0 {
		return rows, sinceID, err
	}
	return rows, rows[len(rows)-1].ID, nil
}

// ActivityList returns steps after sinceID (exclusive), optionally filtered by node.
// Returns items and the new cursor (max id seen).
func (s *explorationActivityStore) ActivityList(nodeID *int64, sinceID int64, limit int) ([]Activity, int64, error) {
	q := s.localHistory()
	if nodeID != nil {
		q.Where("a.node_id = ?", *nodeID)
	}
	return activitySince(q, sinceID, limit)
}

// ActivityListForTerminalIntent is the inherited, incremental-read boundary.
// The intent state check and activity read happen in one statement so a source
// intent reopened between API-level checks cannot expose its new in-flight trace.
// Model reasoning and accounting rows are never inherited.
func (s *explorationActivityStore) ActivityListForTerminalIntent(nodeID, sinceID int64, limit int) ([]Activity, int64, error) {
	return activitySince(s.terminalHistory(nodeID), sinceID, limit)
}

// ActivitySessionFilter selects one UI "session" within a task's activity stream.
// Exactly one field is meaningful:
//   - Main == true  → the main-agent session (worker="mainagent") for one segment
//     (MainSeg; nil/0 = the original segment, which also matches legacy NULL rows).
//   - Worker != ""  → filter by worker name (Plan = "planner").
//     Goal Agent 的第 0 轮拆解也以 worker="planner" 落库，故 Plan 会话完整覆盖 Goal+Planner。
//   - NodeID != nil → a Worker session, filtered by node_id (= intent id).
//
// A zero value (all empty) matches the whole task (no session filter).
type ActivitySessionFilter struct {
	Worker  string
	NodeID  *int64
	Main    bool // main-agent session
	MainSeg *int // segment for the main session (nil == current, resolved by caller; 0 == original)
}

func (f ActivitySessionFilter) apply(q *bun.SelectQuery) *bun.SelectQuery {
	switch {
	case f.NodeID != nil:
		q.Where("a.node_id = ?", *f.NodeID)
	case f.Main:
		q.Where("a.worker = 'mainagent'")
		if f.MainSeg == nil || *f.MainSeg == 0 {
			q.Where("COALESCE(a.main_seg,0) = 0")
		} else {
			q.Where("a.main_seg = ?", *f.MainSeg)
		}
	case f.Worker != "":
		if err := postgresTextError(f.Worker); err != nil {
			return q.Err(err)
		}
		q.Where("a.worker = ?", f.Worker)
	}
	return q
}

func activityBefore(q *bun.SelectQuery, before int64, limit int) ([]Activity, bool, error) {
	if limit <= 0 {
		limit = 200
	}
	if before > 0 {
		q.Where("a.id < ?", before)
	}
	rows, err := readActivities(q.Order("a.id DESC").Limit(limit + 1))
	if err != nil {
		return nil, false, err
	}
	more := len(rows) > limit
	if more {
		rows = rows[:limit]
	}
	slices.Reverse(rows)
	return rows, more, nil
}

// ActivityPage returns one page for reverse (newest-first) pagination of a session:
// up to `limit` steps ending before id `before` (exclusive; before<=0 = the latest
// page), returned in ASCENDING id order for direct display. hasMore reports whether
// still-older steps exist before the returned window (so the client can stop loading
// on scroll-up). Summary-only columns — detail is lazy-loaded via ActivityDetail.
func (s *explorationActivityStore) ActivityPage(f ActivitySessionFilter, before int64, limit int) ([]Activity, bool, error) {
	return activityBefore(f.apply(s.localHistory()), before, limit)
}

// ActivityPageForTerminalIntent is the inherited session-history boundary. It
// combines ownership, terminal-state and row-kind checks in one query, closing
// the race where a previously completed source intent is reopened before paging.
func (s *explorationActivityStore) ActivityPageForTerminalIntent(nodeID, before int64, limit int) ([]Activity, bool, error) {
	return activityBefore(s.terminalHistory(nodeID), before, limit)
}

// ActivityMaxID returns the task's current maximum activity id (0 when empty). It is
// the task-level snapshot cursor handed to the SSE stream so history (id<=cursor) and
// the live tail (id>cursor) meet with no gap — deliberately task-level, not per
// session, since one SSE covers the whole task.
func (s *explorationActivityStore) ActivityMaxID() (int64, error) {
	var id int64
	err := s.activities().ColumnExpr("COALESCE(MAX(a.id),0)").Scan(context.Background(), &id)
	return id, err
}

// ActivityDetail lazily returns the full detail blob for one step.
func (s *explorationActivityStore) ActivityDetail(id int64) (string, error) {
	var detail string
	err := s.activities().Column("a.detail").Where("a.id = ?", id).Scan(context.Background(), &detail)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return detail, err
}

func (s *explorationActivityStore) localTrace() *bun.SelectQuery {
	return s.activities().Where("a.node_id IS NOT NULL").Where("a.kind NOT IN ('thinking','usage')")
}

func readTrace(q *bun.SelectQuery, limit int) ([]Activity, error) {
	if limit <= 0 {
		limit = 500
	}
	return readActivities(q.Column("a.id", "a.node_id", "a.worker", "a.kind", "a.tool", "a.is_error", "a.summary").
		Order("a.id").Limit(limit))
}

func searchTrace(q *bun.SelectQuery, term string, limit int) ([]Activity, error) {
	if limit <= 0 {
		limit = 100
	}
	if err := postgresTextError(term); err != nil {
		return nil, err
	}
	return readTrace(q.Where("a.summary ILIKE ?0 OR a.detail ILIKE ?0", "%"+term+"%"), limit)
}

// ActivityTrace lists one work's steps (by intent/node id) for the trace tools:
// summaries only (detail is lazy — fetch via ActivityByIDs). thinking/usage rows
// are dropped so the caller sees the work's actions + observations, not the
// model's internal reasoning or token-accounting noise.
func (s *explorationActivityStore) ActivityTrace(nodeID int64, limit int) ([]Activity, error) {
	return readTrace(s.localTrace().Where("a.node_id = ?", nodeID), limit)
}

// ActivityTraceForTerminalIntent returns one inherited work trace only while its
// source intent is still terminal at query time.
func (s *explorationActivityStore) ActivityTraceForTerminalIntent(nodeID int64, limit int) ([]Activity, error) {
	return readTrace(s.terminalActivities().Where("a.node_id = ?", nodeID), limit)
}

// ActivityTraceSearch finds steps whose summary OR detail matches q
// (case-insensitive), returning summaries only. nodeID != nil scopes to one work;
// nil searches across ALL works (node_id IS NOT NULL — planner/main steps have no
// node_id, so this cleanly means "worker traces"). thinking/usage rows dropped.
func (s *explorationActivityStore) ActivityTraceSearch(nodeID *int64, q string, limit int) ([]Activity, error) {
	query := s.localTrace()
	if nodeID != nil {
		query.Where("a.node_id = ?", *nodeID)
	}
	return searchTrace(query, q, limit)
}

// ActivityTraceSearchForTerminalIntent is the scoped inherited search variant;
// terminal eligibility is evaluated by the same statement that reads the rows.
func (s *explorationActivityStore) ActivityTraceSearchForTerminalIntent(nodeID int64, q string, limit int) ([]Activity, error) {
	return searchTrace(s.terminalActivities().Where("a.node_id = ?", nodeID), q, limit)
}

// ActivityTraceSearchTerminalIntents searches inherited worker history without
// exposing planner/main rows or work that is still open/running in the source.
func (s *explorationActivityStore) ActivityTraceSearchTerminalIntents(q string, limit int) ([]Activity, error) {
	return searchTrace(s.terminalActivities(), q, limit)
}

// ActivityTraceSearchExcluding keyword-searches every node's steps in this
// exploration EXCEPT one node's own (excludeNodeID) — so a worker's
// search_all_worker_traces doesn't return its own in-progress trace (which is
// already in its context). excludeNodeID<=0 → no exclusion (searches all nodes).
func (s *explorationActivityStore) ActivityTraceSearchExcluding(excludeNodeID int64, q string, limit int) ([]Activity, error) {
	query := s.localTrace()
	if excludeNodeID > 0 {
		query.Where("a.node_id <> ?", excludeNodeID)
	}
	return searchTrace(query, q, limit)
}

func readActivityDetails(q *bun.SelectQuery, ids []int64) ([]Activity, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return readActivities(q.Column("a.id", "a.node_id", "a.kind", "a.tool", "a.is_error", "a.detail").
		Where("a.id IN (?)", bun.In(ids)).Order("a.id"))
}

// ActivityByIDs loads full detail for specific step ids (the trace drill-down),
// scoped to this exploration. thinking rows are skipped (never returned, even if
// their id is asked for). Order is ascending id, not the input order.
func (s *explorationActivityStore) ActivityByIDs(ids []int64) ([]Activity, error) {
	return readActivityDetails(s.activities().Where("a.kind <> 'thinking'"), ids)
}

// ActivityByIDsForTerminalIntents is the inherited-detail read boundary. It
// deliberately excludes node-less planner/main rows, non-intent activities, live
// source work, and thinking. Local callers that need legacy behavior use
// ActivityByIDs instead.
func (s *explorationActivityStore) ActivityByIDsForTerminalIntents(ids []int64) ([]Activity, error) {
	return readActivityDetails(s.terminalActivities(), ids)
}

func resultTokens(core bun.IDB) *bun.SelectQuery {
	return core.NewSelect().TableExpr("activity AS a").Where("a.kind = 'result'").
		ColumnExpr("COALESCE(SUM(a.input_tokens),0) AS input_tokens").
		ColumnExpr("COALESCE(SUM(a.output_tokens),0) AS output_tokens").
		ColumnExpr("COALESCE(SUM(a.cache_read_tokens),0) AS cache_read_tokens").
		ColumnExpr("COALESCE(SUM(a.cache_write_tokens),0) AS cache_write_tokens")
}

// TokenTotal sums token usage across ALL workers for this exploration (whole-task
// total). Same source as TokenStatsByWorker (kind='result' rows), just ungrouped.
func (s *explorationActivityStore) TokenTotal() (TokenUsage, error) {
	var u TokenUsage
	err := resultTokens(s.db.Core).Where("a.exploration_id = ?", s.expID).Scan(context.Background(), &u)
	return u, err
}

// TokenTotalsAll returns the whole-task token total for every exploration in one
// query (exploration_id → total), so the task list can show per-task consumption
// without a query per row.
func (d *DB) TokenTotalsAll() (map[int64]TokenUsage, error) {
	var rows []struct {
		ExplorationID int64
		TokenUsage
	}
	err := resultTokens(d.Core).Column("a.exploration_id").Group("a.exploration_id").Scan(context.Background(), &rows)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]TokenUsage, len(rows))
	for _, row := range rows {
		out[row.ExplorationID] = row.TokenUsage
	}
	return out, nil
}

// LastActivityAll returns the unix time of the most recent activity per
// exploration (exploration_id → max created_at epoch), one query for all tasks.
// Persisted (unlike Engine.LastActivity's in-memory map), so it survives restarts
// and gives终态任务 a stable "ran until" time for computing run duration.
func (d *DB) LastActivityAll() (map[int64]int64, error) {
	return d.Activities().LastActivityAll()
}

// TokenStatsByWorker sums token usage per worker for this exploration (from the
// kind='result' records that carry usage). Used by the per-agent token display.
func (s *explorationActivityStore) TokenStatsByWorker() ([]TokenUsage, error) {
	out := []TokenUsage{}
	err := resultTokens(s.db.Core).Column("a.worker").Where("a.exploration_id = ?", s.expID).
		Group("a.worker").Order("a.worker").Scan(context.Background(), &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// TokenStatsBySession aggregates every persisted completed run, independent of
// activity-history pagination. Main/planner use fixed keys; Worker executions use
// their intent node id, even when a different work#N process handled a retry.
func (s *explorationActivityStore) TokenStatsBySession() ([]SessionTokenUsage, error) {
	out := []SessionTokenUsage{}
	err := resultTokens(s.db.Core).ColumnExpr(`CASE
			WHEN a.worker = 'mainagent' THEN 'main:' || COALESCE(a.main_seg,0)::text
			WHEN a.worker = 'planner' THEN 'plan'
			WHEN n.id IS NOT NULL THEN 'intent:' || n.id::text
			ELSE ''
		END AS session`).
		Join("LEFT JOIN exploration_nodes AS n ON n.id = a.node_id AND n.exploration_id = a.exploration_id AND n.kind = 'intent'").
		Where("a.exploration_id = ?", s.expID).Where("a.worker IN ('mainagent','planner') OR n.id IS NOT NULL").
		Group("session").Order("session").Scan(context.Background(), &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func deleteIntentActivity(ctx context.Context, core bun.IDB, expID, id int64) (int64, error) {
	res, err := core.NewDelete().Table("activity").Where("exploration_id = ?", expID).Where("node_id = ?", id).Exec(ctx)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

type tokenUsageBucket struct {
	Day   time.Time
	Usage TokenUsage
}

// intentTokenRollup returns exactly-once usage grouped by its original UTC day.
// Each result terminates one run. A result carrying usage is authoritative; an
// older error/cancel result without usage falls back to the latest cumulative
// usage frame since the previous result. A trailing frame represents a run that
// was interrupted before its terminal result could be persisted.
func intentTokenRollup(ctx context.Context, tx bun.IDB, explorationID, intentID int64) ([]tokenUsageBucket, error) {
	rows, err := tx.NewSelect().Table("activity").
		Column("kind", "input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens", "created_at").
		Where("exploration_id = ?", explorationID).Where("node_id = ?", intentID).
		Where("kind IN ('usage','result')").Order("id").Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	byDay := make(map[time.Time]TokenUsage)
	add := func(at time.Time, usage TokenUsage) {
		if usage.InputTokens == 0 && usage.OutputTokens == 0 &&
			usage.CacheReadTokens == 0 && usage.CacheWriteTokens == 0 {
			return
		}
		utc := at.UTC()
		day := time.Date(utc.Year(), utc.Month(), utc.Day(), 0, 0, 0, 0, time.UTC)
		total := byDay[day]
		total.add(usage)
		byDay[day] = total
	}

	var pending TokenUsage
	var pendingAt time.Time
	hasPending := false
	for rows.Next() {
		var kind string
		var input, output, read, write sql.NullInt64
		var createdAt time.Time
		if err := rows.Scan(&kind, &input, &output, &read, &write, &createdAt); err != nil {
			return nil, err
		}
		current := TokenUsage{
			InputTokens:      int(input.Int64),
			OutputTokens:     int(output.Int64),
			CacheReadTokens:  int(read.Int64),
			CacheWriteTokens: int(write.Int64),
		}
		hasCurrent := input.Valid || output.Valid || read.Valid || write.Valid
		if kind == "usage" {
			if hasCurrent {
				pending, pendingAt, hasPending = current, createdAt, true
			}
			continue
		}

		if hasCurrent {
			// Preserve a partially populated legacy terminal row by filling only its
			// missing dimensions from the latest cumulative usage frame.
			if hasPending {
				if !input.Valid {
					current.InputTokens = pending.InputTokens
				}
				if !output.Valid {
					current.OutputTokens = pending.OutputTokens
				}
				if !read.Valid {
					current.CacheReadTokens = pending.CacheReadTokens
				}
				if !write.Valid {
					current.CacheWriteTokens = pending.CacheWriteTokens
				}
			}
			add(createdAt, current)
		} else if hasPending {
			add(createdAt, pending)
		}
		pending, pendingAt, hasPending = TokenUsage{}, time.Time{}, false
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if hasPending {
		add(pendingAt, pending)
	}

	buckets := make([]tokenUsageBucket, 0, len(byDay))
	for day, usage := range byDay {
		buckets = append(buckets, tokenUsageBucket{Day: day, Usage: usage})
	}
	sort.Slice(buckets, func(i, j int) bool { return buckets[i].Day.Before(buckets[j].Day) })
	return buckets, nil
}

func (u *TokenUsage) add(other TokenUsage) {
	u.InputTokens += other.InputTokens
	u.OutputTokens += other.OutputTokens
	u.CacheReadTokens += other.CacheReadTokens
	u.CacheWriteTokens += other.CacheWriteTokens
}

// ActivityStore queries tool execution history and statistics from the activity table.
// It borrows the existing database pool.
type ActivityStore interface {
	LastActivityAll() (map[int64]int64, error)
	ListCommands(*int64, string, int, int) ([]CommandRecord, int, error)
	ToolStats(*int64, string) ([]ToolStat, error)
}
type activityStore struct{ db *DB }

// NewActivityStore borrows the initialized shared connection.
func NewActivityStore() ActivityStore { return GetDB().Activities() }

func (d *DB) Activities() ActivityStore {
	if d == nil {
		return nil
	}
	return &activityStore{db: d}
}
func (s *activityStore) ListCommands(id *int64, q string, page, size int) ([]CommandRecord, int, error) {
	return s.db.ListCommands(id, q, page, size)
}
func (s *activityStore) ToolStats(id *int64, q string) ([]ToolStat, error) {
	return s.db.ToolStats(id, q)
}

func (s *activityStore) LastActivityAll() (map[int64]int64, error) {
	var rows []struct{ ExplorationID, LastActivity int64 }
	err := s.db.Core.NewSelect().Table("activity").Column("exploration_id").
		ColumnExpr("EXTRACT(EPOCH FROM MAX(created_at))::bigint AS last_activity").
		Group("exploration_id").Scan(context.Background(), &rows)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(rows))
	for _, row := range rows {
		out[row.ExplorationID] = row.LastActivity
	}
	return out, nil
}

// CommandRecord is a paired tool_use + tool_result from the activity table
// (any tool, not just Bash). Command holds the raw tool input (JSON).
type CommandRecord struct {
	ID        int64     `json:"id"`
	ExpID     int64     `json:"exploration_id"`
	Worker    string    `json:"worker"`
	Tool      string    `json:"tool"`
	Command   string    `json:"command"`
	Output    string    `json:"output"`
	IsError   bool      `json:"is_error"`
	CreatedAt time.Time `json:"created_at"`
}

// commandFilter builds the WHERE clause shared by the tool-execution list and
// its per-tool tally, so the summary always describes exactly the rows the table
// pages through. Returns the clause, its args, and the next placeholder index.
func commandFilter(expID *int64, q string) (string, []any, int) {
	where := `WHERE u.kind = 'tool_use'`
	args := []any{}
	argN := 1

	if expID != nil {
		where += fmt.Sprintf(` AND u.exploration_id = $%d`, argN)
		args = append(args, *expID)
		argN++
	}
	if q != "" {
		where += fmt.Sprintf(` AND (u.tool ILIKE $%d OR u.detail ILIKE $%d)`, argN, argN)
		args = append(args, "%"+q+"%")
		argN++
	}
	return where, args, argN
}

// ToolStat is one tool's execution tally for the usage summary.
type ToolStat struct {
	Tool   string `json:"tool"`
	Total  int    `json:"total"`
	Errors int    `json:"errors"`
}

// ToolStats counts executions grouped by tool under the same filters
// ListCommands takes. Unpaginated on purpose: the tally describes the whole
// filtered set, not the page currently on screen.
func (d *DB) ToolStats(expID *int64, q string) ([]ToolStat, error) {
	where, args, _ := commandFilter(expID, q)

	rows, err := d.Query(`
SELECT COALESCE(NULLIF(u.tool,''),'-') AS tool, COUNT(*) AS total,
       COUNT(*) FILTER (WHERE COALESCE(r.is_error,false)) AS errors
FROM activity u
LEFT JOIN activity r ON r.tool_use_id = u.tool_use_id AND r.kind = 'tool_result'
`+where+`
GROUP BY 1
ORDER BY total DESC, tool ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []ToolStat{}
	for rows.Next() {
		var s ToolStat
		if err := rows.Scan(&s.Tool, &s.Total, &s.Errors); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ListCommands returns tool executions (tool_use + paired tool_result) across all
// explorations, with optional filtering and pagination. Covers every tool, not
// just Bash; q matches the tool name or its input.
func (d *DB) ListCommands(expID *int64, q string, page, size int) ([]CommandRecord, int, error) {
	if size <= 0 {
		size = 50
	}
	if page < 0 {
		page = 0
	}
	offset := page * size

	where, args, argN := commandFilter(expID, q)

	// count
	var total int
	countQ := `SELECT COUNT(*) FROM activity u ` + where
	if err := d.QueryRow(countQ, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	// data query: join tool_use with its tool_result
	dataQ := `
SELECT u.id, u.exploration_id, COALESCE(u.worker,''), COALESCE(u.tool,''), COALESCE(u.detail,''),
       COALESCE(r.detail,''), COALESCE(r.is_error, false), u.created_at
FROM activity u
LEFT JOIN activity r ON r.tool_use_id = u.tool_use_id AND r.kind = 'tool_result'
` + where + `
ORDER BY u.id DESC
LIMIT $` + fmt.Sprintf("%d", argN) + ` OFFSET $` + fmt.Sprintf("%d", argN+1)

	args = append(args, size, offset)
	rows, err := d.Query(dataQ, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	out := []CommandRecord{}
	for rows.Next() {
		var c CommandRecord
		if err := rows.Scan(&c.ID, &c.ExpID, &c.Worker, &c.Tool, &c.Command, &c.Output, &c.IsError, &c.CreatedAt); err != nil {
			return nil, 0, err
		}
		out = append(out, c)
	}
	return out, total, rows.Err()
}
