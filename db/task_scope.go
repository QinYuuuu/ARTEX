package db

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

// TaskScope is one row of a task's test scope — the coverage denominator and the
// per-task authorization edge. Rows come either from insertAssets (source='auto',
// conservative, one per explicitly-inserted asset) or from the add_task_scope tool
// (source='agent', for company / domain / network / ICP / keyword scope).
type TaskScope struct {
	ID        int64  `json:"id"`
	TaskID    int64  `json:"task_id"`
	Kind      string `json:"kind"` // company|root_domain|subdomain|ip|cidr|icp|keyword
	CompanyID *int64 `json:"company_id,omitempty"`
	// CompanyName is resolved for kind=company so callers can label a scope row
	// without a second lookup. Empty when the row is not a company reference.
	CompanyName string `json:"company_name,omitempty"`
	Domain      string `json:"domain,omitempty"`
	Net         string `json:"net,omitempty"`
	Value       string `json:"value,omitempty"`
	Source      string `json:"source"`
	Reason      string `json:"reason,omitempty"`
}

// TaskScopeStore owns task_scope row persistence. Asset matching and coverage
// remain AssetStore responsibilities. Stores borrow their connection or transaction.
type TaskScopeStore interface {
	Upsert(ctx context.Context, scope TaskScope) (bool, error)
	List(ctx context.Context, taskID int64) ([]TaskScope, error)
	ListWithSources(ctx context.Context, taskID int64) ([]TaskScope, error)
	Delete(ctx context.Context, taskID, scopeID int64) (bool, error)
}

type taskScopeStoreImpl struct {
	core bun.IDB
	// conn binds queries to an existing database/sql transaction while legacy
	// asset writes still use it. Bun transactions are supplied directly as core.
	conn bun.IConn
}

var _ TaskScopeStore = (*taskScopeStoreImpl)(nil)

// NewTaskScopeStoreWithDB borrows an independently owned connection.
func NewTaskScopeStoreWithDB(db *DB) TaskScopeStore {
	s := &taskScopeStoreImpl{}
	if db != nil {
		s.core = db.Core
	}
	return s
}

// NewTaskScopeStore borrows the initialized shared connection.
func NewTaskScopeStore() TaskScopeStore {
	return NewTaskScopeStoreWithDB(GetDB())
}

func (s *taskScopeStoreImpl) selectScopes() (*bun.SelectQuery, error) {
	if s.core == nil {
		return nil, ErrDBUninitialized
	}
	q := s.core.NewSelect().
		TableExpr("task_scope AS ts").
		Column("ts.id", "ts.task_id", "ts.kind").
		ColumnExpr("COALESCE(ts.company_id, 0) AS company_id").
		ColumnExpr("COALESCE(c.name, '') AS company_name").
		ColumnExpr("COALESCE(ts.domain, '') AS domain").
		ColumnExpr("COALESCE(ts.net::text, '') AS net").
		ColumnExpr("COALESCE(ts.value, '') AS value").
		Column("ts.source").
		ColumnExpr("COALESCE(ts.reason, '') AS reason").
		Join("LEFT JOIN companies AS c ON c.id = ts.company_id")
	if s.conn != nil {
		q.Conn(s.conn)
	}
	return q, nil
}

// Upsert inserts one scope row, preserving existing provenance on duplicates.
// Invalid task IDs and empty kinds retain the historical no-op behavior.
func (s *taskScopeStoreImpl) Upsert(ctx context.Context, ts TaskScope) (bool, error) {
	if ts.TaskID <= 0 || ts.Kind == "" {
		return false, nil
	}
	if s.core == nil {
		return false, ErrDBUninitialized
	}
	var domainVal, netVal, companyVal, valueVal any
	if ts.Domain != "" {
		domainVal = ts.Domain
	}
	if ts.Net != "" {
		netVal = ts.Net
	}
	if ts.CompanyID != nil && *ts.CompanyID > 0 {
		companyVal = *ts.CompanyID
	}
	if ts.Value != "" {
		valueVal = ts.Value
	}
	src := ts.Source
	if src == "" {
		src = "auto"
	}
	query := s.core.NewInsert().
		Model(&ts).
		ModelTableExpr("task_scope").
		Column("task_id", "kind", "company_id", "domain", "net", "value", "source", "reason").
		Value("company_id", "?", companyVal).
		Value("domain", "?", domainVal).
		Value("net", "?::cidr", netVal).
		Value("value", "?", valueVal).
		Value("source", "?", src).
		Value("reason", "NULLIF(?, '')", ts.Reason).
		On("CONFLICT DO NOTHING").
		Returning("")
	if s.conn != nil {
		query.Conn(s.conn)
	}
	result, err := query.Exec(ctx)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows > 0, err
}

// Delete only removes a scope row owned by taskID.
func (s *taskScopeStoreImpl) Delete(ctx context.Context, taskID, scopeID int64) (bool, error) {
	if s.core == nil {
		return false, ErrDBUninitialized
	}
	query := s.core.NewDelete().
		Table("task_scope").
		Where("id = ?", scopeID).
		Where("task_id = ?", taskID)
	if s.conn != nil {
		query.Conn(s.conn)
	}
	result, err := query.Exec(ctx)
	if err != nil {
		return false, err
	}
	n, _ := result.RowsAffected()
	return n > 0, nil
}

func (s *taskScopeStoreImpl) List(ctx context.Context, taskID int64) ([]TaskScope, error) {
	query, err := s.selectScopes()
	if err != nil {
		return nil, err
	}
	return scanTaskScopes(ctx, query.Where("ts.task_id = ?", taskID).Order("ts.id"))
}

// ListWithSources includes only direct source tasks and keeps the owning TaskID.
func (s *taskScopeStoreImpl) ListWithSources(ctx context.Context, taskID int64) ([]TaskScope, error) {
	query, err := s.selectScopes()
	if err != nil {
		return nil, err
	}
	sourceTasks := s.core.NewSelect().
		TableExpr("task_relations AS relation").
		Column("source.id", "source.exploration_id").
		Join("JOIN tasks AS source ON source.id = relation.source_task_id AND source.deleted_at IS NULL").
		Where("relation.task_id = ?", taskID)
	contextTasks := s.core.NewSelect().
		TableExpr("tasks AS t").
		ColumnExpr("t.id AS task_id").
		Column("t.exploration_id").
		Where("t.id = ?", taskID).
		Where("t.deleted_at IS NULL").
		UnionAll(sourceTasks)
	query.With("context_tasks", contextTasks).
		Join("JOIN context_tasks AS ctx ON ctx.task_id = ts.task_id").
		OrderExpr("CASE WHEN ts.task_id = ? THEN 0 ELSE 1 END", taskID).
		Order("ts.id")
	return scanTaskScopes(ctx, query)
}

func scanTaskScopes(ctx context.Context, query *bun.SelectQuery) ([]TaskScope, error) {
	out := []TaskScope{}
	if err := query.Scan(ctx, &out); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].CompanyID != nil && *out[i].CompanyID <= 0 {
			out[i].CompanyID = nil
		}
	}
	return out, nil
}

// insertCompanies belongs to the task creation transaction. The caller holds
// companyScopeMutationLock and rolls back the transaction on any count mismatch.
func (s *taskScopeStoreImpl) insertCompanies(ctx context.Context, taskID int64, companyIDs []int64) error {
	if s.core == nil {
		return ErrDBUninitialized
	}
	requested := s.core.NewSelect().
		TableExpr("unnest(?::bigint[]) WITH ORDINALITY AS requested(company_id, position)", pgdialect.Array(companyIDs)).
		Column("company_id", "position")
	companyScopes := s.core.NewSelect().
		Table("requested").
		ColumnExpr("?::bigint AS task_id", taskID).
		ColumnExpr("'company' AS kind").
		ColumnExpr("companies.id AS company_id").
		ColumnExpr("'manual' AS source").
		ColumnExpr("'任务创建时关联企业' AS reason").
		Join("JOIN companies ON companies.id = requested.company_id").
		Order("requested.position")
	insert := s.core.NewInsert().
		Table("task_scope").
		TableExpr("(?) AS company_scopes", companyScopes).
		Column("task_id", "kind", "company_id", "source", "reason").
		Returning("company_id")
	query := s.core.NewSelect().
		With("requested", requested).
		With("inserted", insert).
		Table("inserted").
		ColumnExpr("count(*)")
	if s.conn != nil {
		query.Conn(s.conn)
	}

	var inserted int
	if err := query.Scan(ctx, &inserted); err != nil {
		return err
	}
	if inserted != len(companyIDs) {
		return fmt.Errorf("%w: one or more companies do not exist", ErrTaskCompanyNotFound)
	}

	return nil
}
