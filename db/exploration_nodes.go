package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/uptrace/bun"
)

// ExplorationNodeStore manages exploration_nodes and atomic changes to their dependent records.
type ExplorationNodeStore interface {
	ListByKindWithSources(expID int64, kind string, limit int) ([]*Node, error)
	ListByKindPageWithSources(expID int64, kind string, before int64, limit int, q string) (nodes []*Node, hasMore bool, total int, err error)
	GetNodeWithSources(expID, id int64) (*Node, error)

	AddNode(expID int64, kind string, payload map[string]any, priority int, state, origin string, anchors []int64) (int64, error)
	AddGoal(expID int64, payload map[string]any, origin string) (int64, error)
	OriginFactID(expID int64) (int64, error)
	SetNodeState(expID, id int64, state string) error
	UpdateGoalPayload(expID, id int64, text, vulnclass string) error
	DeleteGoal(expID, id int64) error
	GetNode(expID, id int64) (*Node, error)
	Nodes(expID int64, limit int) ([]*Node, error)
	NodesPage(expID int64, f NodeFilter, page, size int) ([]*Node, int, error)
	NodesByIDs(expID int64, ids []int64) ([]*Node, error)
	ListByKind(expID int64, kind string, limit int) ([]*Node, error)
	ListByKindPage(expID int64, kind string, before int64, limit int) ([]*Node, bool, error)
	Stats(expID int64) (map[string]int, error)
	HasOpenGoal(expID int64) (bool, error)
	GoalCountsAll() (map[int64]GoalCounts, error)

	AddIntent(expID int64, payload map[string]any, priority int, anchors []int64, origin string) (int64, error)
	ClaimIntent(expID, id int64, owner string) (bool, error)
	ResetRunningIntents(expID int64) (int64, error)
	ReopenIntent(expID, id int64) (bool, error)
	ReopenBlockedIntents(expID int64) (int64, error)
	SetIntentState(expID, id int64, state string) error
	CompareAndSetIntentState(expID, id int64, expected, state string) (bool, error)
	SetIntentBlockedReason(expID, id int64, reason string) error
	ReopenIntentsByBlockedReason(expID int64, reason string) (int64, error)
	DiscardOpenIntent(expID, id int64) error
	SoftDeleteIntent(expID, id int64, reason string) (string, error)
	CancelIntent(expID, id int64) (IntentCleanup, error)
	CountFinishedIntents(expID int64) (int, error)
	CountOpenIntents(expID int64) (int, error)
	Frontier(expID int64, limit int) ([]*Node, error)
	HasActiveIntent(expID int64) (bool, error)

	ColdStamps(expID int64) (map[int64]*int64, error)
	ApplyStampOps(expID int64, ops []StampOp) error
	ContentVersions(expID int64) (map[int64]int, error)
	ActiveDigests(expID int64) ([]*Node, error)
	AddDigest(expID int64, payload map[string]any, memberIDs []int64) (int64, error)
	SupersedeDigests(expID int64, ids []int64) error
}

type explorationNodeStore struct{ explorationSourceStore }

// NewExplorationNodeStore uses the initialized shared pool.
func NewExplorationNodeStore() ExplorationNodeStore {
	return NewExplorationNodeStoreWithDB(GetDB())
}

// NewExplorationNodeStoreWithDB borrows the caller's database.
func NewExplorationNodeStoreWithDB(d *DB) ExplorationNodeStore {
	if d == nil {
		return nil
	}
	return &explorationNodeStore{explorationSourceStore{db: d}}
}

// Exploration node kinds (exploration_nodes.kind).
const (
	KindBegin   = "begin"   // DEPRECATED: legacy task root; new tasks seed an origin fact (KindFact + StateOrigin) instead
	KindGoal    = "goal"    // a task objective
	KindIntent  = "intent"  // an exploration direction (planner-generated)
	KindFact    = "fact"    // a worker's exploration result/conclusion (incl. negative results), tied to its intent
	KindFinding = "finding" // a confirmed vulnerability (report_finding), distinct from a fact
	KindHint    = "hint"
	KindDigest  = "digest" // a compressed fold of cold intents/facts (cold-digest-spec §1); lossless — members kept, restorable by id
)

// Digest node states (kind='digest'). A digest is 'active' while it renders in
// graph_overview; major compaction retires a merged-away segment to 'superseded'
// (its covers edges repointed to the new digest) — cold-digest-spec §5.1.
const (
	StateDigestActive     = "active"
	StateDigestSuperseded = "superseded"
)

// StateOrigin marks the task root fact (KindFact) seeded at task creation — the
// exploration graph's origin. Every intent traces back to it, so "an intent must
// connect to a fact" holds uniformly from the very first intent. Worker-produced
// facts use state 'confirmed', so this never collides.
const StateOrigin = "origin"

// StateIntentDeleted marks a soft-deleted intent: it drops out of
// the frontier and graph_overview like other terminal states, but keeps its node
// and full lineage. The delete reason lives in exploration_nodes.delete_reason.
const StateIntentDeleted = "deleted"

// Node is a typed reasoning node (= old task_nodes). kind ∈ goal|intent|finding|hint.
type Node struct {
	FindingID     int64           `json:"finding_id,omitempty"` // populated by finding-aware reads; never inferred from ID
	FindingNodeID int64           `json:"finding_node_id,omitempty"`
	TrafficCount  int             `json:"traffic_count,omitempty"`
	ID            int64           `json:"id"`
	Kind          string          `json:"kind"`
	Payload       json.RawMessage `json:"payload"`
	Priority      int             `json:"priority"`
	State         string          `json:"state"`
	Origin        string          `json:"origin,omitempty"`
	Owner         string          `json:"owner,omitempty"`
	BlockedReason string          `json:"blocked_reason,omitempty"`
	DeleteReason  string          `json:"delete_reason,omitempty"` // 仅意图假删除(state='deleted')时非空
	Anchors       []int64         `json:"anchors,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	SourceTaskID  int64           `json:"source_task_id,omitempty"`
	Inherited     bool            `json:"inherited,omitempty"`
}

func insertExplorationNode(ctx context.Context, q *bun.InsertQuery, expID int64, kind string, payload map[string]any, priority int, state, origin string) (int64, error) {
	if err := postgresTextError(kind, state, origin); err != nil {
		return 0, err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	values := map[string]any{
		"exploration_id": expID, "kind": kind, "payload": string(raw),
		"priority": priority, "state": state, "origin": origin,
	}
	var id int64
	err = q.Table("exploration_nodes").Model(&values).Returning("id").Scan(ctx, &id)
	return id, err
}

// AddNode writes a typed reasoning node with optional anchors to asset ids.
func (s *explorationNodeStore) AddNode(expID int64, kind string, payload map[string]any, priority int, state, origin string, anchors []int64) (int64, error) {
	var id int64
	err := s.db.RunInTx(context.Background(), func(ctx context.Context, tx Operator) error {
		nodeID, err := insertExplorationNode(ctx, tx.Core.NewInsert(), expID, kind, payload, priority, state, origin)
		if err != nil {
			return err
		}
		for _, assetID := range anchors {
			if err := insertAnchor(ctx, tx.Core.NewInsert(), nodeID, assetID); err != nil {
				return err
			}
		}
		id = nodeID
		return nil
	})
	return id, err
}

// AddIntent is a convenience: an open intent.
func (s *explorationNodeStore) AddIntent(expID int64, payload map[string]any, priority int, anchors []int64, origin string) (int64, error) {
	if origin == "" {
		origin = "planner"
	}
	return s.AddNode(expID, "intent", payload, priority, "open", origin, anchors)
}

// AddGoal writes a goal node (state open).
func (s *explorationNodeStore) AddGoal(expID int64, payload map[string]any, origin string) (int64, error) {
	return s.AddNode(expID, "goal", payload, 0, "open", origin, nil)
}

// OriginFactID returns this exploration's root fact id — the KindFact node with
// state='origin' seeded at task creation (the task root). Every intent traces
// back to it. Returns 0 (no error) when none exists (legacy explorations created
// under the old 'begin' root, or none yet).
func (s *explorationNodeStore) OriginFactID(expID int64) (int64, error) {
	var id int64
	err := s.nodesByKind(expID, KindFact, "").Column("id").Where("state = ?", StateOrigin).Order("id").Limit(1).Scan(context.Background(), &id)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return id, err
}

func (s *explorationNodeStore) updateNode(expID, id int64) *bun.UpdateQuery {
	return s.db.Core.NewUpdate().Table("exploration_nodes").Where("exploration_id = ?", expID).Where("id = ?", id)
}

// SetNodeState updates any node's state (never deletes). content_version bumps
// so a folded member's state flip invalidates its digest's cached body (§5.3).
func (s *explorationNodeStore) SetNodeState(expID, id int64, state string) error {
	if err := postgresTextError(state); err != nil {
		return err
	}
	_, err := s.updateNode(expID, id).Set("state = ?", state).Set("blocked_reason = NULL").
		Set("content_version = content_version + 1").Exec(context.Background())
	return err
}

// UpdateGoalPayload rewrites a goal node's payload text (and optional vulnclass);
// scoped to kind='goal' so it can never mutate an intent/fact by id. Returns an
// error if no such goal exists in this exploration.
func (s *explorationNodeStore) UpdateGoalPayload(expID, id int64, text, vulnclass string) error {
	payload := map[string]any{"text": text}
	if vulnclass != "" {
		payload["vulnclass"] = vulnclass
	}
	raw, _ := json.Marshal(payload)
	res, err := s.updateNode(expID, id).Set("payload = ?", string(raw)).Where("kind = 'goal'").Exec(context.Background())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("目标不存在")
	}
	return nil
}

// DeleteGoal hard-deletes a goal node; scoped to kind='goal' so it can never drop
// an intent/fact by id. The edges (spawns) and anchors reference it with ON DELETE
// CASCADE, so they go with it; activity.node_id is ON DELETE SET NULL. Returns an
// error if no such goal exists in this exploration.
func (s *explorationNodeStore) DeleteGoal(expID, id int64) error {
	res, err := s.db.Core.NewDelete().Table("exploration_nodes").Where("id = ?", id).
		Where("exploration_id = ?", expID).Where("kind = 'goal'").Exec(context.Background())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("目标不存在")
	}
	return nil
}

func (s *explorationNodeStore) selectNodes(expID int64) *bun.SelectQuery {
	return s.db.Core.NewSelect().Table("exploration_nodes").Where("exploration_id = ?", expID)
}

// Keep the graph projection separate from the columns used for counts and locks.
// Bun maps nullable text to the zero string and copies JSONB into RawMessage.
func graphColumns(q *bun.SelectQuery) *bun.SelectQuery {
	return q.Column("id", "kind", "payload", "priority", "state", "origin", "owner", "blocked_reason", "delete_reason", "created_at")
}

func readNodes(q *bun.SelectQuery) ([]*Node, error) {
	var nodes []*Node
	if err := graphColumns(q).Scan(context.Background(), &nodes); err != nil {
		return nil, err
	}
	return nodes, nil
}

func (s *explorationNodeStore) nodesByKind(expID int64, kind, summary string) *bun.SelectQuery {
	q := s.selectNodes(expID).Where("kind = ?", kind)
	if err := postgresTextError(kind, summary); err != nil {
		return q.Err(err)
	}
	if summary != "" {
		q.Where("payload->>'summary' ILIKE ?", "%"+summary+"%")
	}
	return q
}

// ListByKind lists nodes of a kind (newest first).
func (s *explorationNodeStore) ListByKind(expID int64, kind string, limit int) ([]*Node, error) {
	if limit <= 0 {
		limit = 500
	}
	return readNodes(s.nodesByKind(expID, kind, "").Order("id DESC").Limit(limit))
}

// ListByKindPage returns one newest-first page of nodes of a kind for reverse
// pagination: up to `limit` nodes with id < `before` (before<=0 = the newest page).
// hasMore reports whether still-older nodes exist, so a client (e.g. the worker
// session list) can page past the old fixed cap instead of losing older intents.
func (s *explorationNodeStore) ListByKindPage(expID int64, kind string, before int64, limit int) ([]*Node, bool, error) {
	if limit <= 0 {
		limit = 300
	}
	nodes, err := s.listByKindPageFiltered(expID, kind, before, limit, "")
	if err != nil {
		return nil, false, err
	}
	hasMore := len(nodes) > limit
	if hasMore {
		nodes = nodes[:limit]
	}
	return nodes, hasMore, nil
}

// listByKindPageFiltered is ListByKindPage with an optional summary keyword
// filter (payload->>'summary' ILIKE %q%). Fetches one extra row so the caller can
// probe hasMore. Empty q = no filter. Newest-first by id.
func (s *explorationNodeStore) listByKindPageFiltered(expID int64, kind string, before int64, limit int, q string) ([]*Node, error) {
	query := s.nodesByKind(expID, kind, q)
	if before > 0 {
		query.Where("id < ?", before)
	}
	return readNodes(query.Order("id DESC").Limit(limit + 1))
}

// countByKindFiltered counts nodes of a kind under the same summary filter, for a
// page's total. Empty q = count all of that kind.
func (s *explorationNodeStore) countByKindFiltered(expID int64, kind, q string) (int, error) {
	return s.nodesByKind(expID, kind, q).Count(context.Background())
}

// CountFinishedIntents counts this exploration's intents in a terminal explored
// state (done/blocked/exhausted) — graph_overview's done_intents_total, so the planner
// knows recent_done_intents (capped at a recent window) is a truncated view and
// stays cautious about "already tried" dedup. Excludes 'stopped' (killed/deleted),
// matching exactly what recent_done_intents surfaces.
func (s *explorationNodeStore) CountFinishedIntents(expID int64) (int, error) {
	return s.nodesByKind(expID, KindIntent, "").Where("state IN ('done','blocked','exhausted')").Count(context.Background())
}

// CountOpenIntents counts this exploration's open intents — graph_overview's
// frontier_open, so the planner knows open_intents (capped at the top-N by
// priority) is a truncated view and there may be more claimable work.
func (s *explorationNodeStore) CountOpenIntents(expID int64) (int, error) {
	return s.nodesByKind(expID, KindIntent, "").Where("state = 'open'").Count(context.Background())
}

// GetNode returns one node of this exploration by id (nil, nil if not found).
func (s *explorationNodeStore) GetNode(expID, id int64) (*Node, error) {
	var n Node
	err := graphColumns(s.selectNodes(expID)).Where("id = ?", id).Scan(context.Background(), &n)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &n, nil
}

// Nodes lists all nodes (for graph viz).
func (s *explorationNodeStore) Nodes(expID int64, limit int) ([]*Node, error) {
	if limit <= 0 {
		limit = 2000
	}
	return readNodes(s.selectNodes(expID).Order("id").Limit(limit))
}

// NodeFilter narrows a NodesPage query. Empty fields include every value.
type NodeFilter struct {
	Kinds  []string // exploration_nodes.kind
	States []string // exploration_nodes.state
	Query  string   // case-insensitive substring over payload text / origin
	Asc    bool     // true = oldest first (replay); default newest first (broadcast)
}

// NodesPage returns one 1-based page of this exploration's nodes plus the total
// matching count. The 播报板 reads the graph as a time series, so it pages in SQL
// rather than pulling the whole graph like Nodes does. Ordering is by id, which
// is BIGSERIAL and therefore creation order — stable when several nodes share a
// created_at second.
func (s *explorationNodeStore) NodesPage(expID int64, f NodeFilter, page, size int) ([]*Node, int, error) {
	if page < 1 {
		page = 1
	}
	if size <= 0 {
		size = 20
	}
	if size > 200 {
		size = 200
	}
	q := s.selectNodes(expID)
	if len(f.Kinds) > 0 {
		if err := postgresTextError(f.Kinds...); err != nil {
			return nil, 0, err
		}
		q.Where("kind IN (?)", bun.In(f.Kinds))
	}
	if len(f.States) > 0 {
		if err := postgresTextError(f.States...); err != nil {
			return nil, 0, err
		}
		q.Where("state IN (?)", bun.In(f.States))
	}
	if term := strings.TrimSpace(f.Query); term != "" {
		if err := postgresTextError(term); err != nil {
			return nil, 0, err
		}
		like := "%" + term + "%"
		q.WhereGroup(" AND ", func(group *bun.SelectQuery) *bun.SelectQuery {
			group.Where("payload::text ILIKE ?", like).WhereOr("COALESCE(origin,'') ILIKE ?", like)
			// UI accepts a node ID with or without the leading '#'.
			if id, err := strconv.ParseInt(strings.TrimPrefix(term, "#"), 10, 64); err == nil {
				group.WhereOr("id = ?", id)
			}
			return group
		})
	}
	total, err := q.Count(context.Background())
	if err != nil {
		return nil, 0, err
	}
	if f.Asc {
		q.Order("id ASC")
	} else {
		q.Order("id DESC")
	}
	// Avoid wrapping a large page back to the start in Bun's int32 offset.
	if total == 0 || page-1 > (total-1)/size {
		return nil, total, nil
	}
	nodes, err := readNodes(q.Limit(size).Offset((page - 1) * size))
	if err != nil {
		return nil, 0, err
	}
	return nodes, total, nil
}

// NodesByIDs loads the given nodes of this exploration in id order. Used to
// resolve the neighbours of a 播报板 page without fetching the whole graph.
func (s *explorationNodeStore) NodesByIDs(expID int64, ids []int64) ([]*Node, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return readNodes(s.selectNodes(expID).Where("id IN (?)", bun.In(ids)).Order("id"))
}

// Frontier returns open intents ordered by priority desc then id (FIFO tiebreak).
func (s *explorationNodeStore) Frontier(expID int64, limit int) ([]*Node, error) {
	if limit <= 0 {
		limit = 50
	}
	return readNodes(s.nodesByKind(expID, KindIntent, "").Where("state = 'open'").Order("priority DESC", "id ASC").Limit(limit))
}

// HasActiveIntent reports whether this exploration has any intent still in play
// (state open OR running). Used to decide whether to kick the FIRST planner round:
// a seeded task's intent may already have been claimed (open→running) by a worker
// before the check, so counting only 'open' (Frontier) races with worker claim and
// wrongly kicks a redundant first round. Counting open+running is race-proof.
func (s *explorationNodeStore) HasActiveIntent(expID int64) (bool, error) {
	return s.nodesByKind(expID, KindIntent, "").Where("state IN ('open','running')").Exists(context.Background())
}

// HasOpenGoal reports whether this exploration still has any goal in state 'open'.
// false ⇒ 所有目标已 met/abandoned（或本任务无目标）⇒ 进入 goalless（人工直投）分支：
// planner 停跑，任务是否结束改由 frontier 是否抽干决定。met 与 abandoned 都算"已了结"。
func (s *explorationNodeStore) HasOpenGoal(expID int64) (bool, error) {
	return s.nodesByKind(expID, KindGoal, "").Where("state = 'open'").Exists(context.Background())
}

// Stats returns node counts grouped by kind (for dashboard).
func (s *explorationNodeStore) Stats(expID int64) (map[string]int, error) {
	var rows []struct {
		Kind  string
		Total int
	}
	err := s.selectNodes(expID).Column("kind").ColumnExpr("count(*) AS total").Group("kind").Scan(context.Background(), &rows)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int, len(rows))
	for _, row := range rows {
		out[row.Kind] = row.Total
	}
	return out, nil
}

// GoalCounts is the goal summary.
type GoalCounts struct{ Total, Met int }

// GoalCountsAll returns goal totals (total / met) per exploration id, one query
// for all tasks — used by listTasks so the task list shows progress for every task.
func (s *explorationNodeStore) GoalCountsAll() (map[int64]GoalCounts, error) {
	var rows []struct {
		ExplorationID int64
		GoalCounts
	}
	err := s.db.Core.NewSelect().Table("exploration_nodes").Column("exploration_id").
		ColumnExpr("count(*) AS total").ColumnExpr("count(*) FILTER (WHERE state = 'met') AS met").
		Where("kind = 'goal'").Group("exploration_id").Scan(context.Background(), &rows)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]GoalCounts, len(rows))
	for _, row := range rows {
		out[row.ExplorationID] = row.GoalCounts
	}
	return out, nil
}

// ErrIntentStateConflict marks a failed compare-and-set transition. Callers use
// it to distinguish an expected control race (HTTP 409) from a storage failure.
var ErrIntentStateConflict = errors.New("intent state changed concurrently")

func (s *explorationNodeStore) reopenIntents(expID int64) *bun.UpdateQuery {
	return s.db.Core.NewUpdate().Table("exploration_nodes").Where("exploration_id = ?", expID).
		Where("kind = 'intent'").Set("state = 'open'").Set("completed_at = NULL").Set("blocked_reason = NULL")
}

func updateIntentRows(q *bun.UpdateQuery) (int64, error) {
	res, err := q.Exec(context.Background())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ClaimIntent atomically moves an open intent to running. Returns true if claimed.
func (s *explorationNodeStore) ClaimIntent(expID, id int64, owner string) (bool, error) {
	if err := postgresTextError(owner); err != nil {
		return false, err
	}
	n, err := updateIntentRows(s.updateNode(expID, id).Where("kind = 'intent'").Where("state = 'open'").
		Set("state = 'running'").Set("owner = ?", owner))
	return n == 1, err
}

// ResetRunningIntents returns any intent left in 'running' back to 'open' so it
// is re-claimed. Called on startup: a 'running' intent with no live worker (a
// backend restart or crashed worker goroutine left it stuck) would otherwise spin
// forever in the UI. Workers resume from their transcript, so reopening is safe.
func (s *explorationNodeStore) ResetRunningIntents(expID int64) (int64, error) {
	return updateIntentRows(s.reopenIntents(expID).Where("state = 'running'"))
}

// ReopenIntent flips ONE not-successfully-finished intent (blocked/exhausted/stopped)
// back to 'open' so a worker re-claims it (graph writes it already produced stay).
// The worker resumes from its prior LLM transcript instead of restarting from scratch.
// done/open/running are left untouched. Returns whether a row changed. Used by "重跑".
func (s *explorationNodeStore) ReopenIntent(expID, id int64) (bool, error) {
	n, err := updateIntentRows(s.reopenIntents(expID).Where("id = ?", id).Where("state IN ('blocked','exhausted','stopped')"))
	return n > 0, err
}

// ReopenBlockedIntents flips EVERY 'blocked' intent in this exploration back to 'open'
// (batch rerun after e.g. an LLM/network outage that blocked many at once). Returns the
// number reopened. Workers resume from their transcripts; kept graph writes remain.
func (s *explorationNodeStore) ReopenBlockedIntents(expID int64) (int64, error) {
	return updateIntentRows(s.reopenIntents(expID).Where("state = 'blocked'"))
}

func (s *explorationNodeStore) intentTransition(expID, id int64, state string) *bun.UpdateQuery {
	q := s.updateNode(expID, id).Where("kind = 'intent'")
	if err := postgresTextError(state); err != nil {
		return q.Err(err)
	}
	q.Set("state = ?", state).Set("blocked_reason = NULL").Set("content_version = content_version + 1")
	switch state {
	case "done", "blocked", "exhausted", "stopped":
		return q.Set("completed_at = now()")
	default:
		return q.Set("completed_at = NULL")
	}
}

func (s *explorationNodeStore) SetIntentState(expID, id int64, state string) error {
	_, err := s.intentTransition(expID, id, state).Exec(context.Background())
	return err
}

// CompareAndSetIntentState transitions one local intent only when its current
// state still matches expected. It is the state boundary used by pause/resume and
// worker settlement, so a stale API read cannot overwrite a concurrent finish.
func (s *explorationNodeStore) CompareAndSetIntentState(expID, id int64, expected, state string) (bool, error) {
	if err := postgresTextError(expected); err != nil {
		return false, err
	}
	n, err := updateIntentRows(s.intentTransition(expID, id, state).Where("state = ?", expected))
	return n == 1, err
}

func (s *explorationNodeStore) SetIntentBlockedReason(expID, id int64, reason string) error {
	if err := postgresTextError(reason); err != nil {
		return err
	}
	_, err := s.updateNode(expID, id).Where("kind = 'intent'").Set("state = 'blocked'").
		Set("blocked_reason = NULLIF(?, '')", reason).Set("completed_at = now()").Exec(context.Background())
	return err
}

func (s *explorationNodeStore) ReopenIntentsByBlockedReason(expID int64, reason string) (int64, error) {
	if err := postgresTextError(reason); err != nil {
		return 0, err
	}
	return updateIntentRows(s.reopenIntents(expID).Where("state = 'blocked'").Where("blocked_reason = ?", reason))
}

// DiscardOpenIntent compensates a follow-up creation when task admission fails.
// The task execution gate must still be held by the caller, so the intent cannot
// be claimed between this check and deletion. Edges and anchors cascade with the
// node; activity is deleted explicitly because its node FK otherwise becomes NULL.
func (s *explorationNodeStore) DiscardOpenIntent(expID, id int64) error {
	return s.db.RunInTx(context.Background(), func(ctx context.Context, tx Operator) error {
		if _, err := deleteIntentActivity(ctx, tx.Core, expID, id); err != nil {
			return err
		}
		res, err := tx.Core.NewDelete().Table("exploration_nodes").Where("id = ?", id).
			Where("exploration_id = ?", expID).Where("kind = 'intent'").Where("state = 'open'").Exec(ctx)
		if err != nil {
			return err
		}
		removed, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if removed != 1 {
			return fmt.Errorf("open intent %d was not available for admission rollback", id)
		}
		return nil
	})
}

// IntentCleanup summarizes the blackboard records removed when a user cancels
// one worker intent. Global assets and traffic are deliberately not part of this
// operation; exploration anchors disappear only because their owning nodes do.
type IntentCleanup struct {
	Intents    int64 `json:"intents"`
	Facts      int64 `json:"facts"`
	Findings   int64 `json:"findings"`
	Activities int64 `json:"activities"`
}

func lockedIntent(core bun.IDB, expID, id int64) *bun.SelectQuery {
	return core.NewSelect().Table("exploration_nodes").Where("exploration_id = ?", expID).
		Where("id = ?", id).Where("kind = 'intent'").For("UPDATE")
}

// SoftDeleteIntent 假删除一个待领/运行中/已暂停的意图:置 state='deleted' 并把用户填写的
// 删除原因记入 delete_reason 字段,保留意图节点及其全部产出/血缘(不再像旧实现那样在图上
// 另挂一条 fact)。返回删除前意图的 summary,供 planner 通知使用。副会话随删除态一并清理。
// 调用方须先停掉运行中的 worker,避免其后续写入。
func (s *explorationNodeStore) SoftDeleteIntent(expID, id int64, reason string) (string, error) {
	var summary string
	err := s.db.RunInTx(context.Background(), func(ctx context.Context, tx Operator) error {
		var err error
		summary, err = softDeleteIntentTx(ctx, tx.Core, expID, id, reason)
		return err
	})
	return summary, err
}

func softDeleteIntentTx(ctx context.Context, tx bun.IDB, expID, id int64, reason string) (string, error) {
	var state string
	var rawPayload []byte
	if err := lockedIntent(tx, expID, id).Column("state", "payload").Scan(ctx, &state, &rawPayload); err != nil {
		if err == sql.ErrNoRows {
			return "", fmt.Errorf("intent not found")
		}
		return "", err
	}
	if state != "running" && state != "paused" && state != "open" {
		return "", fmt.Errorf("%w: intent state %s cannot be deleted", ErrIntentStateConflict, state)
	}
	if err := postgresTextError(reason); err != nil {
		return "", err
	}
	if _, err := tx.NewUpdate().Table("exploration_nodes").Set("state = 'deleted'").
		Set("delete_reason = ?", reason).Set("blocked_reason = NULL").
		Set("content_version = content_version + 1").Set("completed_at = now()").
		Where("id = ?", id).Where("exploration_id = ?", expID).Exec(ctx); err != nil {
		return "", err
	}
	// 主意图审计轨迹保留,但副问答会话随删除态原子清理(延迟快照会拒绝它)。
	if _, err := tx.NewDelete().Table("side_question_sessions").Where("intent_id = ?", id).Exec(ctx); err != nil {
		return "", err
	}
	var summary string
	var p map[string]any
	if json.Unmarshal(rawPayload, &p) == nil {
		if sm, ok := p["summary"].(string); ok {
			summary = sm
		}
	}
	return summary, nil
}

// CancelIntent 物理删除一个意图,以及"仅由该意图支撑"的全部独占子孙节点——从该意图沿
// yields/derived_from 向下可达、且所有父节点(所有指向它的边的源)都落在删除集内的节点。
// goal 与 origin fact 永不删除;还被删除集之外的意图/digest 引用的共享节点也保留,以免破坏
// 其它分支、产生断链。被删的每个 intent 先做 token rollup(保留不可逆计量)并清理其 activity
// 与副会话;被删的 finding 先删 findings 表行(node_id FK 为 ON DELETE SET NULL,否则留孤儿)。
// 边随节点 CASCADE 清理,整个清理保持在一个事务内。调用方须先停掉运行中的 worker 防止其后续写入。
func (s *explorationNodeStore) CancelIntent(expID, id int64) (IntentCleanup, error) {
	var out IntentCleanup
	err := s.db.RunInTx(context.Background(), func(ctx context.Context, tx Operator) error {
		var err error
		out, err = cancelIntentTx(ctx, tx.Core, expID, id)
		return err
	})
	return out, err
}

func cancelIntentTx(ctx context.Context, tx bun.IDB, expID, id int64) (IntentCleanup, error) {
	var out IntentCleanup
	// 锁定意图行确认存在(幂等:已删则 not found)。状态不校验——真删除对任何状态成立,
	// running 的 worker 由调用方先停。
	if err := lockedIntent(tx, expID, id).Column("id").Scan(ctx, new(int64)); err != nil {
		if err == sql.ErrNoRows {
			return out, fmt.Errorf("intent not found")
		}
		return out, err
	}

	// 载入全图节点(判 protected)与边(算向下可达 + 父集)。图规模对真实任务很小。
	kind := map[int64]string{}
	protected := map[int64]bool{}
	var nodes []struct {
		ID          int64
		Kind, State string
	}
	if err := tx.NewSelect().Table("exploration_nodes").Column("id", "kind", "state").
		Where("exploration_id = ?", expID).Scan(ctx, &nodes); err != nil {
		return out, err
	}
	for _, node := range nodes {
		kind[node.ID] = node.Kind
		if node.Kind == KindGoal || (node.Kind == KindFact && node.State == StateOrigin) {
			protected[node.ID] = true
		}
	}

	// All incoming relations protect shared nodes, including digest coverage.
	parentsOf := map[int64][]int64{}
	downOf := map[int64][]int64{}
	edges, err := readEdges(ctx, explorationEdges(tx, expID))
	if err != nil {
		return out, err
	}
	for _, e := range edges {
		parentsOf[e.To] = append(parentsOf[e.To], e.From)
		if e.Rel == RelYields || e.Rel == RelDerivedFrom {
			downOf[e.From] = append(downOf[e.From], e.To)
		}
	}

	// 独占级联:从意图向下扩展,一个节点入删除集当且仅当它未被保护、且它的每个父都已在集内
	// (即除了经过被删节点外再无来路)。迭代到不动点。
	del := map[int64]bool{id: true}
	for changed := true; changed; {
		changed = false
		for src := range del {
			for _, dst := range downOf[src] {
				if del[dst] || protected[dst] {
					continue
				}
				exclusive := true
				for _, p := range parentsOf[dst] {
					if !del[p] {
						exclusive = false
						break
					}
				}
				if exclusive {
					del[dst] = true
					changed = true
				}
			}
		}
	}

	// 按类型分桶。
	var ids, intentIDs, findingIDs []int64
	for nid := range del {
		ids = append(ids, nid)
		switch kind[nid] {
		case KindIntent:
			intentIDs = append(intentIDs, nid)
			out.Intents++
		case KindFact:
			out.Facts++
		case KindFinding:
			findingIDs = append(findingIDs, nid)
			out.Findings++
		}
	}

	// 每个被删意图:token rollup(保留不可逆计量)后清 activity。rollup 行 node_id 为 NULL,
	// 不会被下面按 node_id 的删除命中。
	for _, iid := range intentIDs {
		tokenBuckets, err := intentTokenRollup(ctx, tx, expID, iid)
		if err != nil {
			return out, err
		}
		removed, err := deleteIntentActivity(ctx, tx, expID, iid)
		if err != nil {
			return out, err
		}
		out.Activities += removed
		for _, bucket := range tokenBuckets {
			metadata, _ := json.Marshal(map[string]any{
				"cancelled_intent_id": iid,
				"token_day":           bucket.Day.Format(time.DateOnly),
				"token_rollup":        true,
			})
			values := map[string]any{
				"exploration_id": expID, "worker": "token-ledger", "kind": "result",
				"summary": fmt.Sprintf("已取消意图 #%d 的 Token 计量", iid), "metadata": string(metadata),
				"input_tokens": bucket.Usage.InputTokens, "output_tokens": bucket.Usage.OutputTokens,
				"cache_read_tokens": bucket.Usage.CacheReadTokens, "cache_write_tokens": bucket.Usage.CacheWriteTokens,
				"created_at": bucket.Day,
			}
			if _, err := tx.NewInsert().Table("activity").Model(&values).Exec(ctx); err != nil {
				return out, err
			}
		}
		if _, err := tx.NewDelete().Table("side_question_sessions").Where("intent_id = ?", iid).Exec(ctx); err != nil {
			return out, err
		}
	}

	// finding 节点删除前先删 findings 表行(否则留 node_id=NULL 的孤儿)。
	for _, fid := range findingIDs {
		if _, err := tx.NewDelete().Table("findings").Where("node_id = ?", fid).Exec(ctx); err != nil {
			return out, err
		}
	}

	// 删节点(边随 CASCADE 清理)。逐个删并核对行数,防并发改动。
	var removed int64
	for _, nid := range ids {
		res, err := tx.NewDelete().Table("exploration_nodes").Where("id = ?", nid).Where("exploration_id = ?", expID).Exec(ctx)
		if err != nil {
			return out, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			removed += n
		}
	}
	if removed != int64(len(ids)) {
		return out, fmt.Errorf("intent cleanup changed concurrently")
	}
	return out, nil
}

// ColdStamps returns cold_since_round for every foldable node (intent/fact):
// id → *round (nil when the node is hot / unstamped). Used to compute the ≥R
// debounce and to know which stamps to set/clear this round.
func (s *explorationNodeStore) ColdStamps(expID int64) (map[int64]*int64, error) {
	var rows []struct {
		ID             int64
		ColdSinceRound *int64
	}
	err := s.selectNodes(expID).Column("id", "cold_since_round").Where("kind IN ('intent','fact')").Scan(context.Background(), &rows)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]*int64, len(rows))
	for _, row := range rows {
		out[row.ID] = row.ColdSinceRound
	}
	return out, nil
}

// StampOp is one cold_since_round change: Set stamps Round; !Set clears it.
type StampOp struct {
	ID    int64
	Set   bool
	Round int64
}

// ApplyStampOps writes a batch of cold_since_round changes in one transaction.
func (s *explorationNodeStore) ApplyStampOps(expID int64, ops []StampOp) error {
	if len(ops) == 0 {
		return nil
	}
	return s.db.RunInTx(context.Background(), func(ctx context.Context, tx Operator) error {
		for _, op := range ops {
			var round *int64
			if op.Set {
				round = &op.Round
			}
			_, err := tx.Core.NewUpdate().Table("exploration_nodes").Set("cold_since_round = ?", round).
				Where("id = ?", op.ID).Where("exploration_id = ?", expID).Exec(ctx)
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// ContentVersions returns id → content_version for all nodes (§5.3 signature).
func (s *explorationNodeStore) ContentVersions(expID int64) (map[int64]int, error) {
	var rows []struct {
		ID             int64
		ContentVersion int
	}
	if err := s.selectNodes(expID).Column("id", "content_version").Scan(context.Background(), &rows); err != nil {
		return nil, err
	}
	out := make(map[int64]int, len(rows))
	for _, row := range rows {
		out[row.ID] = row.ContentVersion
	}
	return out, nil
}

// ActiveDigests returns the exploration's live digest nodes (state='active'),
// oldest first.
func (s *explorationNodeStore) ActiveDigests(expID int64) ([]*Node, error) {
	return readNodes(s.nodesByKind(expID, KindDigest, "").Where("state = ?", StateDigestActive).Order("id"))
}

// AddDigest writes one digest node and its covers edges (digest→member) in a
// single transaction. payload is the digest body + member_ids + generation +
// signature (see cold-digest §1). Returns the new digest id.
func (s *explorationNodeStore) AddDigest(expID int64, payload map[string]any, memberIDs []int64) (int64, error) {
	var id int64
	err := s.db.RunInTx(context.Background(), func(ctx context.Context, tx Operator) error {
		nodeID, err := insertExplorationNode(ctx, tx.Core.NewInsert(), expID, KindDigest, payload, 0, StateDigestActive, "compactor")
		if err != nil {
			return err
		}
		for _, member := range memberIDs {
			if member == nodeID {
				continue
			}
			q := tx.Core.NewInsert().On("CONFLICT (exploration_id, src_id, rel, dst_id) DO NOTHING")
			if err := insertExplorationEdge(ctx, q, expID, nodeID, RelCovers, member); err != nil {
				return err
			}
		}
		id = nodeID
		return nil
	})
	return id, err
}

// SupersedeDigests retires digest nodes (state→superseded) AND removes their
// covers edges, atomically, so the active-coverage set (CoveredMembers) never
// double-counts a member during a major recompaction (§5.1). The digest node
// itself is kept (node_detail can still resolve it).
func (s *explorationNodeStore) SupersedeDigests(expID int64, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	return s.db.RunInTx(context.Background(), func(ctx context.Context, tx Operator) error {
		for _, id := range ids {
			_, err := tx.Core.NewDelete().Table("exploration_edges").Where("exploration_id = ?", expID).
				Where("src_id = ?", id).Where("rel = ?", RelCovers).Exec(ctx)
			if err != nil {
				return err
			}
			_, err = tx.Core.NewUpdate().Table("exploration_nodes").Set("state = ?", StateDigestSuperseded).
				Where("id = ?", id).Where("exploration_id = ?", expID).Where("kind = ?", KindDigest).Exec(ctx)
			if err != nil {
				return err
			}
		}
		return nil
	})
}
