package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/google/uuid"
)

// SideRequestStore persists side-question snapshots, requests and history.
type SideRequestStore interface {
	Request(context.Context, string) (*dto.SideRequest, error)
	History(context.Context, string, int64, int) ([]dto.SideRequest, error)
	Current(context.Context, string) (*dto.SideRequest, error)
	Snapshot(context.Context, string) (*dto.SideQuestionSnapshot, error)
	Existing(context.Context, string, string) (*dto.SideRequest, error)
	SaveSnapshot(context.Context, dto.SideQuestionSnapshot) error
	Start(context.Context, dto.SideQuestionSnapshot, string, string) (*dto.SideRequest, bool, error)
	Clear(context.Context, string) error
	Update(context.Context, dto.SideRequest) (bool, error)
	Memory(context.Context, dto.SideRequest) (dto.SideQuestionMemory, error)
	ReplayPage(context.Context, dto.SideRequest, int64) ([]dto.SideRequest, error)
	SaveMemory(context.Context, dto.SideRequest, dto.SideQuestionMemory) error
	Interrupt(context.Context) error
}

type sideRequestStore struct{ db *DB }

// NewSideRequestStore borrows the initialized shared connection pool.
func NewSideRequestStore() SideRequestStore {
	db := GetDB()
	if db == nil {
		return nil
	}
	return &sideRequestStore{db: db}
}

var ErrSideBusy = errors.New("当前会话已有旁路问题正在回答")
var ErrSideParentGone = errors.New("旁路父会话已删除或归档")

// Lock the real parent before the side session, also covering soft task/intent
// deletion. A delayed checkpoint cannot recreate data after archive cleanup.
func lockSideParent(ctx context.Context, tx *sql.Tx, p dto.SideQuestionParent) error {
	var id int64
	var err error
	if p.ConversationID > 0 {
		err = tx.QueryRowContext(ctx, `SELECT id FROM conversations WHERE id=$1 FOR SHARE`, p.ConversationID).Scan(&id)
	} else {
		err = tx.QueryRowContext(ctx, `SELECT id FROM tasks WHERE id=$1 AND exploration_id=$2 AND deleted_at IS NULL AND archived_at IS NULL FOR SHARE`, p.TaskID, p.ExplorationID).Scan(&id)
		if err == nil && p.IntentID > 0 {
			err = tx.QueryRowContext(ctx, `SELECT id FROM exploration_nodes WHERE id=$1 AND exploration_id=$2 AND kind='intent' AND state<>'stopped' FOR SHARE`, p.IntentID, p.ExplorationID).Scan(&id)
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ErrSideParentGone
	}
	return err
}

func nullableSideID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

func (s *sideRequestStore) SaveSnapshot(ctx context.Context, snapshot dto.SideQuestionSnapshot) error {
	b, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	parent := snapshot.Parent
	if err = lockSideParent(ctx, tx, parent); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
INSERT INTO side_question_sessions(session_key,conversation_id,task_id,exploration_id,intent_id,run_id,version,snapshot)
VALUES($1,$2,$3,$4,$5,$6,$7,$8)
ON CONFLICT(session_key) DO UPDATE
SET run_id=EXCLUDED.run_id, version=EXCLUDED.version, snapshot=EXCLUDED.snapshot
WHERE (side_question_sessions.run_id,side_question_sessions.version)<(EXCLUDED.run_id,EXCLUDED.version)`,
		parent.Key(), nullableSideID(parent.ConversationID), nullableSideID(parent.TaskID),
		nullableSideID(parent.ExplorationID), nullableSideID(parent.IntentID),
		snapshot.RunID, snapshot.Version, string(jsonbClean(b)))
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *sideRequestStore) Snapshot(ctx context.Context, key string) (*dto.SideQuestionSnapshot, error) {
	var b []byte
	err := s.db.Core.NewSelect().Table("side_question_sessions").Column("snapshot").
		Where("session_key = ?", key).Scan(ctx, &b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var snapshot dto.SideQuestionSnapshot
	err = json.Unmarshal(b, &snapshot)
	return &snapshot, err
}

const sideCols = `id,ordinal,session_key,generation,client_id,question,answer,status,error,model,snapshot_at,created_at,sequence,usage,context_info`

func scanSide(row interface{ Scan(...any) error }) (dto.SideRequest, error) {
	var e dto.SideRequest
	var model, usage, info []byte
	err := row.Scan(&e.ID, &e.Ordinal, &e.SessionKey, &e.Generation, &e.ClientID, &e.Question, &e.Answer, &e.Status, &e.Error, &model, &e.SnapshotAt, &e.CreatedAt, &e.Sequence, &usage, &info)
	if err != nil {
		return e, err
	}
	if err = json.Unmarshal(model, &e.Model); err != nil {
		return e, err
	}
	if err = json.Unmarshal(info, &e.Context); err != nil {
		return e, err
	}
	err = json.Unmarshal(usage, &e.Usage)
	return e, err
}

func scanOptionalSideRequest(row *sql.Row) (*dto.SideRequest, error) {
	e, err := scanSide(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &e, err
}

func (s *sideRequestStore) Existing(ctx context.Context, key, clientID string) (*dto.SideRequest, error) {
	return scanOptionalSideRequest(s.db.QueryRowContext(ctx, `
SELECT `+sideCols+` FROM side_question_requests
WHERE session_key=$1 AND client_id=$2
  AND generation=(SELECT generation FROM side_question_sessions WHERE session_key=$1)`, key, clientID))
}

func (s *sideRequestStore) Request(ctx context.Context, id string) (*dto.SideRequest, error) {
	return scanOptionalSideRequest(s.db.QueryRowContext(ctx, `SELECT `+sideCols+` FROM side_question_requests WHERE id=$1`, id))
}

func (s *sideRequestStore) Current(ctx context.Context, key string) (*dto.SideRequest, error) {
	return scanOptionalSideRequest(s.db.QueryRowContext(ctx, `
SELECT `+sideCols+` FROM side_question_requests WHERE session_key=$1 AND status='running'`, key))
}

func (s *sideRequestStore) History(ctx context.Context, key string, before int64, limit int) ([]dto.SideRequest, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT `+sideCols+` FROM side_question_requests
WHERE session_key=$1 AND ($2::bigint=0 OR ordinal<$2)
ORDER BY ordinal DESC LIMIT $3`, key, before, limit)
	if err != nil {
		return nil, err
	}
	return scanSideRequests(rows, []dto.SideRequest{})
}

func scanSideRequests(rows *sql.Rows, out []dto.SideRequest) ([]dto.SideRequest, error) {
	defer rows.Close()
	for rows.Next() {
		e, err := scanSide(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *sideRequestStore) Start(ctx context.Context, snapshot dto.SideQuestionSnapshot, clientID, question string) (*dto.SideRequest, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	if err = lockSideParent(ctx, tx, snapshot.Parent); err != nil {
		return nil, false, err
	}
	key := snapshot.Parent.Key()
	var generation int64
	if err = tx.QueryRowContext(ctx, `SELECT generation FROM side_question_sessions WHERE session_key=$1 FOR UPDATE`, key).Scan(&generation); err != nil {
		return nil, false, err
	}
	e, err := scanSide(tx.QueryRowContext(ctx, `
SELECT `+sideCols+` FROM side_question_requests
WHERE session_key=$1 AND generation=$2 AND client_id=$3`, key, generation, clientID))
	if err == nil {
		if e.Question != question {
			return nil, false, fmt.Errorf("同一请求 ID 不能用于不同问题")
		}
		return &e, false, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}
	var busy bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM side_question_requests WHERE session_key=$1 AND status='running')`, key).Scan(&busy); err != nil {
		return nil, false, err
	}
	if busy {
		return nil, false, ErrSideBusy
	}
	model, err := json.Marshal(snapshot.Model)
	if err != nil {
		return nil, false, err
	}
	e, err = scanSide(tx.QueryRowContext(ctx, `
INSERT INTO side_question_requests(id,session_key,generation,client_id,question,status,model,snapshot_at)
VALUES($1,$2,$3,$4,$5,'running',$6,$7) RETURNING `+sideCols,
		uuid.NewString(), key, generation, clientID, question, string(model), snapshot.CapturedAt))
	if err != nil {
		return nil, false, err
	}
	return &e, true, tx.Commit()
}

// Conditional updates cannot resurrect deleted history or overwrite a terminal
// cancellation with a late provider callback.
func (s *sideRequestStore) Update(ctx context.Context, e dto.SideRequest) (bool, error) {
	usage, err := json.Marshal(e.Usage)
	if err != nil {
		return false, err
	}
	info, err := json.Marshal(e.Context)
	if err != nil {
		return false, err
	}
	r, err := s.db.ExecContext(ctx, `UPDATE side_question_requests r SET answer=$2,status=$3,error=$4,sequence=$5,usage=$6,context_info=$7
WHERE r.id=$1 AND r.status='running' AND r.sequence<$5 AND EXISTS(SELECT 1 FROM side_question_sessions s WHERE s.session_key=r.session_key AND s.generation=r.generation)`, e.ID, e.Answer, e.Status, e.Error, e.Sequence, string(usage), string(info))
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n == 1, err
}

func (s *sideRequestStore) Clear(ctx context.Context, key string) error {
	return s.db.RunInTx(ctx, func(ctx context.Context, tx Operator) error {
		_, err := tx.Core.NewUpdate().Table("side_question_sessions").
			Set("generation = generation + 1").Set("memory = '{}'").
			Where("session_key = ?", key).Exec(ctx)
		if err != nil {
			return err
		}
		_, err = tx.Core.NewDelete().Table("side_question_requests").
			Where("session_key = ?", key).Exec(ctx)
		return err
	})
}

func (s *sideRequestStore) Memory(ctx context.Context, e dto.SideRequest) (dto.SideQuestionMemory, error) {
	var memory dto.SideQuestionMemory
	var raw []byte
	err := s.db.Core.NewSelect().TableExpr("side_question_sessions AS s").Column("s.memory").
		Join("JOIN side_question_requests AS r ON r.session_key = s.session_key AND r.generation = s.generation").
		Where("r.id = ?", e.ID).Where("s.generation = ?", e.Generation).Where("r.status = 'running'").
		Scan(ctx, &raw)
	if err != nil {
		return memory, err
	}
	err = json.Unmarshal(raw, &memory)
	return memory, err
}

// ReplayPage returns completed requests after the summary cursor and before the admitted request.
func (s *sideRequestStore) ReplayPage(ctx context.Context, e dto.SideRequest, after int64) ([]dto.SideRequest, error) {
	rows, err := s.db.Core.NewSelect().Table("side_question_requests").ColumnExpr(sideCols).
		Where("session_key = ?", e.SessionKey).Where("generation = ?", e.Generation).
		Where("status = 'completed'").Where("ordinal > ?", after).Where("ordinal < ?", e.Ordinal).
		Order("ordinal").Limit(20).Rows(ctx)
	if err != nil {
		return nil, err
	}
	return scanSideRequests(rows, nil)
}

func (s *sideRequestStore) SaveMemory(ctx context.Context, e dto.SideRequest, memory dto.SideQuestionMemory) error {
	raw, err := json.Marshal(memory)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, `UPDATE side_question_sessions s SET memory=$3 WHERE s.session_key=$1 AND s.generation=$2
AND EXISTS(SELECT 1 FROM side_question_requests r WHERE r.id=$4 AND r.session_key=s.session_key AND r.generation=s.generation AND r.status='running')`, e.SessionKey, e.Generation, string(raw), e.ID)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return ErrSideParentGone
	}
	return err
}

func (s *sideRequestStore) Interrupt(ctx context.Context) error {
	_, err := s.db.Core.NewUpdate().Table("side_question_requests").
		Set("status = 'interrupted'").Set("error = ?", "服务重启，回答已中断").
		Set("sequence = sequence + 1").Where("status = 'running'").Exec(ctx)
	return err
}
