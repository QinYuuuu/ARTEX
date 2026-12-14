package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/uptrace/bun"
)

// FindingRetestStore owns finding_retests persistence, including the atomic
// transaction that captures a finding snapshot and creates its conversation.
type FindingRetestStore interface {
	ListActiveFindingRetests(ctx context.Context) ([]ActiveFindingRetest, error)
	CreateFindingRetest(ctx context.Context, findingID int64, notes string) (*FindingRetest, *Conversation, bool, error)
	ListFindingRetests(findingID int64) ([]*FindingRetest, error)
	FindingRetestForConversation(ctx context.Context, conversationID int64) (*FindingRetest, error)
	FailPendingRetestForConversation(conversationID int64, reason string) error
	StartFindingRetest(ctx context.Context, id int64) (bool, error)
	RecordFindingRetestResult(ctx context.Context, conversationID int64, verdict, summary, evidence string) error
	FinishFindingRetest(id int64, status, reason string) error
	RecoverInterruptedRetests(context.Context) error
}

type findingRetestStore struct{ db *DB }

var _ FindingRetestStore = (*findingRetestStore)(nil)

func NewFindingRetestStore() FindingRetestStore {
	return NewFindingRetestStoreWithDB(GetDB())
}

func NewFindingRetestStoreWithDB(d *DB) FindingRetestStore {
	if d == nil {
		return nil
	}
	return &findingRetestStore{d}
}

const FindingRetestAgentKey = "retester"

var ErrRetestNotRunning = errors.New("本次复测已结束或尚未开始，请从漏洞详情发起新的复测")

// FindingRetest is an immutable historical test once its conversation turn ends.
// Snapshot is only loaded for the agent, never sent with the history list.
type FindingRetest struct {
	ID             int64           `json:"id"`
	FindingID      int64           `json:"finding_id"`
	ConversationID *int64          `json:"conversation_id"`
	Status         string          `json:"status"`
	Verdict        string          `json:"verdict"`
	Notes          string          `json:"notes"`
	Snapshot       json.RawMessage `json:"snapshot,omitempty"`
	Summary        string          `json:"summary"`
	Evidence       string          `json:"evidence"`
	Error          string          `json:"error"`
	CreatedAt      time.Time       `json:"created_at"`
	StartedAt      *time.Time      `json:"started_at"`
	FinishedAt     *time.Time      `json:"finished_at"`
}

const retestCols = `id, finding_id, conversation_id, status, verdict, notes, summary, evidence, error, created_at, started_at, finished_at`

// ActiveFindingRetest is the small status payload polled by the findings list.
// Finding IDs use the same string representation as the findings API.
type ActiveFindingRetest struct {
	ID             int64  `json:"id"`
	FindingID      int64  `json:"finding_id,string"`
	ConversationID int64  `json:"conversation_id"`
	Status         string `json:"status"`
}

func (d *findingRetestStore) ListActiveFindingRetests(ctx context.Context) ([]ActiveFindingRetest, error) {
	items := []ActiveFindingRetest{}
	err := d.db.Core.NewSelect().Table("finding_retests").Column("id", "finding_id", "conversation_id", "status").
		Where("status IN ('pending','running')").Where("conversation_id IS NOT NULL").Order("id").Scan(ctx, &items)
	if err != nil {
		return nil, err
	}
	return items, nil
}

func selectRetests(core bun.IDB) *bun.SelectQuery {
	return core.NewSelect().Table("finding_retests").ColumnExpr(retestCols)
}

func readRetest(ctx context.Context, q *bun.SelectQuery) (*FindingRetest, error) {
	var r FindingRetest
	err := q.Scan(ctx, &r)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// CreateFindingRetest atomically snapshots the source, creates its conversation
// and persists the first message. A finding row lock deduplicates simultaneous
// clicks across clients; an existing active run is returned without dispatching.
func (d *findingRetestStore) CreateFindingRetest(ctx context.Context, findingID int64, notes string) (*FindingRetest, *Conversation, bool, error) {
	tx, err := d.db.Core.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, false, err
	}
	defer tx.Rollback()
	var title string
	var snapshot []byte
	assets := tx.NewSelect().TableExpr("assets AS a").ColumnExpr("jsonb_agg(to_jsonb(a))").
		Where("f.asset_ids @> to_jsonb(ARRAY[a.id])")
	constraints := tx.NewSelect().TableExpr("task_constraints AS c").ColumnExpr("jsonb_agg(to_jsonb(c))").
		Join("JOIN tasks AS t ON t.exploration_id = c.exploration_id").Where("t.id = f.task_id")
	err = tx.NewSelect().TableExpr("findings AS f").
		ColumnExpr("COALESCE(NULLIF(f.name,''), NULLIF(f.vulnclass,''), '未分类')").
		ColumnExpr(`jsonb_build_object('finding', to_jsonb(f),
			'assets', COALESCE((?), '[]'::jsonb),
			'constraints', COALESCE((?), '[]'::jsonb))`, assets, constraints).
		Where("f.id = ?", findingID).For("UPDATE OF f").Scan(ctx, &title, &snapshot)
	if err != nil {
		return nil, nil, false, err
	}
	r, err := readRetest(ctx, selectRetests(tx).Where("finding_id = ?", findingID).Where("status IN ('pending','running')"))
	if err != nil {
		return nil, nil, false, err
	}
	if r != nil {
		return r, nil, false, nil
	}
	// Keep the title within the same limit as ordinary conversations.
	if runes := []rune(title); len(runes) > 100 {
		title = string(runes[:100])
	}
	conversation := map[string]any{"agent_key": FindingRetestAgentKey, "title": fmt.Sprintf("复测 #%d · %s", findingID, title)}
	var c Conversation
	if err := tx.NewInsert().Table("conversations").Model(&conversation).Returning(convCols).Scan(ctx, &c); err != nil {
		return nil, nil, false, err
	}
	c.Pinned = c.PinnedAt != nil
	notes = strings.TrimSpace(notes)
	if err := postgresTextError(notes); err != nil {
		return nil, nil, false, err
	}
	values := map[string]any{"finding_id": findingID, "conversation_id": c.ID, "notes": notes, "snapshot": string(snapshot)}
	r = &FindingRetest{}
	if err := tx.NewInsert().Table("finding_retests").Model(&values).Returning(retestCols).Scan(ctx, r); err != nil {
		return nil, nil, false, err
	}
	message := map[string]any{"conversation_id": c.ID, "worker": FindingRetestAgentKey, "kind": "user",
		"summary": fmt.Sprintf("请复测漏洞 #%d", findingID), "detail": r.InitialMessage()}
	if _, err := tx.NewInsert().Table("conversation_activities").Model(&message).Exec(ctx); err != nil {
		return nil, nil, false, err
	}
	if err = tx.Commit(); err != nil {
		return nil, nil, false, err
	}
	return r, &c, true, nil
}

func (r *FindingRetest) InitialMessage() string {
	msg := fmt.Sprintf("请复测漏洞 #%d。先调用 get_finding_retest_context 读取本会话关联的原始证据与约束，再执行针对性验证，最后调用 record_finding_retest_result 保存结论。", r.FindingID)
	if r.Notes != "" {
		msg += "\n\n本次复测补充说明：\n" + r.Notes
	}
	return msg
}

func (d *findingRetestStore) ListFindingRetests(findingID int64) ([]*FindingRetest, error) {
	out := []*FindingRetest{}
	err := selectRetests(d.db.Core).Where("finding_id = ?", findingID).Order("id DESC").Scan(context.Background(), &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (d *findingRetestStore) FindingRetestForConversation(ctx context.Context, conversationID int64) (*FindingRetest, error) {
	return readRetest(ctx, selectRetests(d.db.Core).Column("snapshot").Where("conversation_id = ?", conversationID))
}

// FailPendingRetestForConversation seals a conversation's unfinished retest when
// the runner could not even load it — the retest ID is unknown on that path, so
// the conversation ID is the only handle. Without it a transient read error
// leaves the row 'pending' forever: the findings list keeps showing 复测中 and
// every later 发起复测 is deduped against a run that is not happening, with only
// a process restart (RecoverFindingRetests) able to clear it.
func (d *findingRetestStore) FailPendingRetestForConversation(conversationID int64, reason string) error {
	if err := postgresTextError(reason); err != nil {
		return err
	}
	_, err := d.db.Core.NewUpdate().Table("finding_retests").Set("status = 'failed'").Set("error = ?", reason).
		Set("finished_at = now()").Where("conversation_id = ?", conversationID).
		Where("status IN ('pending','running')").Exec(context.Background())
	return err
}

func (d *findingRetestStore) StartFindingRetest(ctx context.Context, id int64) (bool, error) {
	res, err := d.db.Core.NewUpdate().Table("finding_retests").Set("status = 'running'").Set("started_at = now()").
		Where("id = ?", id).Where("status = 'pending'").Exec(ctx)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// RecordFindingRetestResult never accepts a finding ID: ownership comes from the
// runtime conversation. Identical retries are safe; a second verdict is refused.
func (d *findingRetestStore) RecordFindingRetestResult(ctx context.Context, conversationID int64, verdict, summary, evidence string) error {
	if verdict != "reproduced" && verdict != "fixed" && verdict != "inconclusive" {
		return errors.New("verdict 必须为 reproduced / fixed / inconclusive")
	}
	summary, evidence = strings.TrimSpace(summary), strings.TrimSpace(evidence)
	if summary == "" || evidence == "" {
		return errors.New("summary 与 evidence 不能为空；无法确认时说明实际检查及阻塞原因")
	}
	if len(summary) > 16000 || len(evidence) > 128000 {
		return errors.New("复测结论过长（summary ≤ 16KB，evidence ≤ 128KB）")
	}
	if err := postgresTextError(summary, evidence); err != nil {
		return err
	}
	res, err := d.db.Core.NewUpdate().Table("finding_retests").Set("verdict = ?", verdict).Set("summary = ?", summary).
		Set("evidence = ?", evidence).Where("conversation_id = ?", conversationID).Where("status = 'running'").
		Where("verdict = '' OR (verdict = ? AND summary = ? AND evidence = ?)", verdict, summary, evidence).Exec(ctx)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrRetestNotRunning
	}
	return nil
}

// FinishFindingRetest seals the result. Cancellation/failure takes precedence
// over a staged verdict so an interrupted test cannot appear successfully fixed.
// Only a newly completed fixed verdict updates triage, in the same transaction.
func (d *findingRetestStore) FinishFindingRetest(id int64, status, reason string) error {
	if status != "completed" && status != "failed" && status != "stopped" {
		return errors.New("invalid terminal retest status")
	}
	ctx := context.Background()
	tx, err := d.db.Core.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Lock the finding before the retest, matching creation and cascading deletion.
	var findingID int64
	owner := tx.NewSelect().Table("finding_retests").Column("finding_id").Where("id = ?", id)
	err = tx.NewSelect().Table("findings").Column("id").Where("id = (?)", owner).For("UPDATE").Scan(ctx, &findingID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // Finding/retest already deleted.
	}
	if err != nil {
		return err
	}
	var finalStatus, verdict string
	if err := postgresTextError(reason); err != nil {
		return err
	}
	err = tx.NewUpdate().Table("finding_retests").
		Set("status = CASE WHEN ?0 = 'completed' AND verdict = '' THEN 'failed' ELSE ?0 END", status).
		Set("error = CASE WHEN ? = 'completed' AND verdict = '' THEN 'Agent 未保存复测结论，请查看会话后重新复测' ELSE ? END", status, reason).
		Set("finished_at = now()").Where("id = ?", id).Where("status IN ('pending','running')").
		Returning("status, verdict").Scan(ctx, &finalStatus, &verdict)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // A replay must not overwrite a later manual triage decision.
	}
	if err != nil {
		return err
	}
	if finalStatus == "completed" && verdict == "fixed" {
		// Reuse the locked triage and event write used by manual status changes.
		if _, _, _, _, err := setFindingStatusTx(ctx, tx, findingID, FindingFixed); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (d *DB) RecoverFindingRetests() error {
	return NewFindingRetestStoreWithDB(d).RecoverInterruptedRetests(context.Background())
}

func (s *findingRetestStore) RecoverInterruptedRetests(ctx context.Context) error {
	_, err := s.db.Core.NewUpdate().Table("finding_retests").
		Set("status = ?", "stopped").
		Set("error = ?", "服务重启，复测已中断，请重新发起").
		Set("finished_at = now()").
		Where("status IN (?, ?)", "pending", "running").Exec(ctx)
	return err
}

// Legacy DB entry points forward to the table store; queries have one implementation.
func (d *DB) ListActiveFindingRetests(ctx context.Context) ([]ActiveFindingRetest, error) {
	return NewFindingRetestStoreWithDB(d).ListActiveFindingRetests(ctx)
}

func (d *DB) CreateFindingRetest(ctx context.Context, findingID int64, notes string) (*FindingRetest, *Conversation, bool, error) {
	return NewFindingRetestStoreWithDB(d).CreateFindingRetest(ctx, findingID, notes)
}

func (d *DB) ListFindingRetests(findingID int64) ([]*FindingRetest, error) {
	return NewFindingRetestStoreWithDB(d).ListFindingRetests(findingID)
}

func (d *DB) FindingRetestForConversation(ctx context.Context, conversationID int64) (*FindingRetest, error) {
	return NewFindingRetestStoreWithDB(d).FindingRetestForConversation(ctx, conversationID)
}

func (d *DB) FailPendingRetestForConversation(conversationID int64, reason string) error {
	return NewFindingRetestStoreWithDB(d).FailPendingRetestForConversation(conversationID, reason)
}

func (d *DB) StartFindingRetest(ctx context.Context, id int64) (bool, error) {
	return NewFindingRetestStoreWithDB(d).StartFindingRetest(ctx, id)
}

func (d *DB) RecordFindingRetestResult(ctx context.Context, conversationID int64, verdict, summary, evidence string) error {
	return NewFindingRetestStoreWithDB(d).RecordFindingRetestResult(ctx, conversationID, verdict, summary, evidence)
}

func (d *DB) FinishFindingRetest(id int64, status, reason string) error {
	return NewFindingRetestStoreWithDB(d).FinishFindingRetest(id, status, reason)
}
