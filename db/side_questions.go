package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/google/uuid"
	"github.com/uptrace/bun"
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
func lockSideParent(ctx context.Context, tx bun.IDB, p dto.SideQuestionParent) error {
	lock := func(q *bun.SelectQuery) error {
		var id int64
		err := q.Column("id").For("SHARE").Scan(ctx, &id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrSideParentGone
		}
		return err
	}
	if p.ConversationID > 0 {
		return lock(tx.NewSelect().Table("conversations").Where("id = ?", p.ConversationID))
	}
	err := lock(tx.NewSelect().Table("tasks").Where("id = ?", p.TaskID).Where("exploration_id = ?", p.ExplorationID).
		Where("deleted_at IS NULL").Where("archived_at IS NULL"))
	if err != nil || p.IntentID <= 0 {
		return err
	}
	return lock(tx.NewSelect().Table("exploration_nodes").Where("id = ?", p.IntentID).
		Where("exploration_id = ?", p.ExplorationID).Where("kind = 'intent'").Where("state <> 'stopped'"))
}

func (s *sideRequestStore) SaveSnapshot(ctx context.Context, snapshot dto.SideQuestionSnapshot) error {
	b, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	p := snapshot.Parent
	values := map[string]any{
		"session_key": p.Key(), "conversation_id": bun.NullZero(p.ConversationID), "task_id": bun.NullZero(p.TaskID),
		"exploration_id": bun.NullZero(p.ExplorationID), "intent_id": bun.NullZero(p.IntentID),
		"run_id": snapshot.RunID, "version": snapshot.Version, "snapshot": string(jsonbClean(b)),
	}
	return s.db.RunInTx(ctx, func(ctx context.Context, tx Operator) error {
		if err := lockSideParent(ctx, tx.Core, p); err != nil {
			return err
		}
		_, err := tx.Core.NewInsert().Table("side_question_sessions").Model(&values).
			On("CONFLICT (session_key) DO UPDATE").Set("run_id = EXCLUDED.run_id").
			Set("version = EXCLUDED.version").Set("snapshot = EXCLUDED.snapshot").
			Where("(side_question_sessions.run_id, side_question_sessions.version) < (EXCLUDED.run_id, EXCLUDED.version)").Exec(ctx)
		return err
	})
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

const sideCols = `id, ordinal, session_key, generation, client_id, question, answer, status, error,
 model, snapshot_at, created_at, sequence, usage, context_info AS context`

func sideRequests(core bun.IDB) *bun.SelectQuery {
	return core.NewSelect().Table("side_question_requests").ColumnExpr(sideCols)
}

func optionalSideRequest(ctx context.Context, q *bun.SelectQuery) (*dto.SideRequest, error) {
	var e dto.SideRequest
	err := q.Scan(ctx, &e)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

func (s *sideRequestStore) Existing(ctx context.Context, key, clientID string) (*dto.SideRequest, error) {
	generation := s.db.Core.NewSelect().Table("side_question_sessions").Column("generation").Where("session_key = ?", key)
	return optionalSideRequest(ctx, sideRequests(s.db.Core).Where("session_key = ?", key).
		Where("client_id = ?", clientID).Where("generation = (?)", generation).Err(postgresTextError(key, clientID)))
}

func (s *sideRequestStore) Request(ctx context.Context, id string) (*dto.SideRequest, error) {
	return optionalSideRequest(ctx, sideRequests(s.db.Core).Where("id = ?", id).Err(postgresTextError(id)))
}

func (s *sideRequestStore) Current(ctx context.Context, key string) (*dto.SideRequest, error) {
	return optionalSideRequest(ctx, sideRequests(s.db.Core).Where("session_key = ?", key).
		Where("status = 'running'").Err(postgresTextError(key)))
}

func (s *sideRequestStore) History(ctx context.Context, key string, before int64, limit int) ([]dto.SideRequest, error) {
	out := []dto.SideRequest{}
	if limit < 0 {
		return nil, errors.New("LIMIT must not be negative")
	}
	q := sideRequests(s.db.Core).Where("session_key = ?", key).Err(postgresTextError(key))
	if before != 0 {
		q.Where("ordinal < ?", before)
	}
	if limit == 0 {
		q.Where("false")
	}
	if err := q.Order("ordinal DESC").Limit(limit).Scan(ctx, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *sideRequestStore) Start(ctx context.Context, snapshot dto.SideQuestionSnapshot, clientID, question string) (*dto.SideRequest, bool, error) {
	if err := postgresTextError(clientID, question); err != nil {
		return nil, false, err
	}
	var request *dto.SideRequest
	var created bool
	err := s.db.RunInTx(ctx, func(ctx context.Context, tx Operator) error {
		if err := lockSideParent(ctx, tx.Core, snapshot.Parent); err != nil {
			return err
		}
		key := snapshot.Parent.Key()
		var generation int64
		if err := tx.Core.NewSelect().Table("side_question_sessions").Column("generation").
			Where("session_key = ?", key).For("UPDATE").Scan(ctx, &generation); err != nil {
			return err
		}

		existing, err := optionalSideRequest(ctx, sideRequests(tx.Core).Where("session_key = ?", key).
			Where("generation = ?", generation).Where("client_id = ?", clientID))
		if err != nil {
			return err
		}
		if existing != nil {
			if existing.Question != question {
				return errors.New("同一请求 ID 不能用于不同问题")
			}
			request = existing
			return nil
		}
		busy, err := tx.Core.NewSelect().Table("side_question_requests").Where("session_key = ?", key).
			Where("status = 'running'").Exists(ctx)
		if err != nil {
			return err
		}
		if busy {
			return ErrSideBusy
		}
		model, err := json.Marshal(snapshot.Model)
		if err != nil {
			return err
		}
		values := map[string]any{
			"id": uuid.NewString(), "session_key": key, "generation": generation, "client_id": clientID,
			"question": question, "status": "running", "model": string(model), "snapshot_at": snapshot.CapturedAt,
		}
		var e dto.SideRequest
		if err := tx.Core.NewInsert().Table("side_question_requests").Model(&values).Returning(sideCols).Scan(ctx, &e); err != nil {
			return err
		}
		request, created = &e, true
		return nil
	})
	return request, created, err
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
	session := s.db.Core.NewSelect().TableExpr("side_question_sessions AS s").ColumnExpr("1").
		Where("s.session_key = r.session_key").Where("s.generation = r.generation")
	r, err := s.db.Core.NewUpdate().TableExpr("side_question_requests AS r").
		Set("answer = ?", e.Answer).Set("status = ?", e.Status).Set("error = ?", e.Error).Set("sequence = ?", e.Sequence).
		Set("usage = ?", string(usage)).Set("context_info = ?", string(info)).
		Where("r.id = ?", e.ID).Where("r.status = 'running'").Where("r.sequence < ?", e.Sequence).
		Where("EXISTS (?)", session).Err(postgresTextError(e.ID, e.Answer, e.Status, e.Error)).Exec(ctx)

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
	var out []dto.SideRequest
	err := sideRequests(s.db.Core).Where("session_key = ?", e.SessionKey).Where("generation = ?", e.Generation).
		Where("status = 'completed'").Where("ordinal > ?", after).Where("ordinal < ?", e.Ordinal).
		Order("ordinal").Limit(20).Scan(ctx, &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *sideRequestStore) SaveMemory(ctx context.Context, e dto.SideRequest, memory dto.SideQuestionMemory) error {
	raw, err := json.Marshal(memory)
	if err != nil {
		return err
	}
	running := s.db.Core.NewSelect().TableExpr("side_question_requests AS r").ColumnExpr("1").
		Where("r.id = ?", e.ID).Where("r.session_key = s.session_key").Where("r.generation = s.generation").Where("r.status = 'running'")
	result, err := s.db.Core.NewUpdate().TableExpr("side_question_sessions AS s").Set("memory = ?", string(raw)).
		Where("s.session_key = ?", e.SessionKey).Where("s.generation = ?", e.Generation).Where("EXISTS (?)", running).
		Err(postgresTextError(e.SessionKey, e.ID)).Exec(ctx)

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
