package db

import (
	"context"
	"time"
)

// AssetInterceptRule is one row of asset_intercept_rules — a global asset
// blocklist entry. Unlike intercept_rules (which matches tool name / input),
// these match the *target asset*: an exact/fuzzy domain·ip·url, or a CIDR range.
// This layer only stores rules; the matching/enforcement logic lives elsewhere.
type AssetInterceptRule struct {
	ID      int64  `json:"id"`
	Enabled bool   `json:"enabled"`
	Kind    string `json:"kind"` // exact_domain|exact_ip|exact_url|fuzzy_domain|fuzzy_ip|fuzzy_url|cidr
	Pattern string `json:"pattern"`
	Note    string `json:"note"`
	Builtin bool   `json:"builtin"`
	// Action 仅用于任务级规则：'block'=拦截 'allow'=允许(白名单)。
	// 全局规则(asset_intercept_rules)不带此列，恒为空，视为拦截。
	Action    string    `json:"action,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

const assetInterceptRuleCols = `id, enabled, kind, pattern, note, builtin, created_at, updated_at`

// AssetInterceptStore owns persistence for the global asset blocklist.
type AssetInterceptStore interface {
	List(context.Context) ([]AssetInterceptRule, error)
	Create(context.Context, AssetInterceptRule) (AssetInterceptRule, error)
	Update(context.Context, int64, AssetInterceptRule) (AssetInterceptRule, error)
	Delete(context.Context, int64) error
	Toggle(context.Context, int64, bool) error
}

type assetInterceptStore struct{ db *DB }

func NewAssetInterceptStore() AssetInterceptStore { return NewAssetInterceptStoreWithDB(GetDB()) }
func NewAssetInterceptStoreWithDB(pg *DB) AssetInterceptStore {
	if pg == nil {
		return nil
	}
	return &assetInterceptStore{db: pg}
}

func (s *assetInterceptStore) List(ctx context.Context) ([]AssetInterceptRule, error) {
	var rows []AssetInterceptRule
	err := s.db.Core.NewSelect().Table("asset_intercept_rules").ColumnExpr(assetInterceptRuleCols).
		OrderExpr("builtin DESC, id DESC").Scan(ctx, &rows)
	return rows, err
}

func (s *assetInterceptStore) Create(ctx context.Context, in AssetInterceptRule) (AssetInterceptRule, error) {
	// Only editable fields are accepted; the database supplies IDs and timestamps.
	values := map[string]any{"enabled": in.Enabled, "kind": in.Kind, "pattern": in.Pattern, "note": in.Note, "builtin": false}
	var row AssetInterceptRule
	err := s.db.Core.NewInsert().Model(&values).Table("asset_intercept_rules").Returning(assetInterceptRuleCols).Scan(ctx, &row)
	return row, err
}

func (s *assetInterceptStore) Update(ctx context.Context, id int64, in AssetInterceptRule) (AssetInterceptRule, error) {
	var row AssetInterceptRule
	err := s.db.Core.NewUpdate().Table("asset_intercept_rules").
		Set("enabled = ?", in.Enabled).Set("kind = ?", in.Kind).Set("pattern = ?", in.Pattern).Set("note = ?", in.Note).
		Where("id = ?", id).Returning(assetInterceptRuleCols).Scan(ctx, &row)
	return row, err
}

func (s *assetInterceptStore) Delete(ctx context.Context, id int64) error {
	_, err := s.db.Core.NewDelete().Table("asset_intercept_rules").Where("id = ?", id).Exec(ctx)
	return err
}

func (s *assetInterceptStore) Toggle(ctx context.Context, id int64, enabled bool) error {
	_, err := s.db.Core.NewUpdate().Table("asset_intercept_rules").Set("enabled = ?", enabled).Where("id = ?", id).Exec(ctx)
	return err
}

// TaskInterceptRuleInput is one task-level rule supplied at task creation.
// Action: 'block'=拦截 'allow'=允许(白名单)；空视为 'block'。
type TaskInterceptRuleInput struct {
	Enabled bool   `json:"enabled"`
	Action  string `json:"action"`
	Kind    string `json:"kind"`
	Pattern string `json:"pattern"`
	Note    string `json:"note"`
}

const taskInterceptRuleCols = `id, enabled, action, kind, pattern, note, created_at, updated_at`

// ListTaskInterceptRules returns a task's rules (both block and allow) as
// AssetInterceptRule (Builtin always false; Action carries block/allow). taskID
// <= 0 returns nothing.
func (s *assetStoreImpl) ListTaskInterceptRules(taskID int64) ([]AssetInterceptRule, error) {
	if taskID <= 0 {
		return nil, nil
	}
	var out []AssetInterceptRule
	err := s.db.Core.NewSelect().Table("task_intercept_rules").ColumnExpr(taskInterceptRuleCols).
		Where("task_id = ?", taskID).Order("action", "id").Scan(context.Background(), &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func normalizeRuleAction(action string) string {
	if action == "allow" {
		return "allow"
	}
	return "block"
}

func taskInterceptValues(action, kind, pattern, note string, enabled bool) (map[string]any, error) {
	if err := postgresTextError(kind, pattern, note); err != nil {
		return nil, err
	}
	return map[string]any{"enabled": enabled, "action": normalizeRuleAction(action), "kind": kind, "pattern": pattern, "note": note}, nil
}

// CreateTaskInterceptRule inserts a rule under a task.
func (s *assetStoreImpl) CreateTaskInterceptRule(taskID int64, action, kind, pattern, note string, enabled bool) (AssetInterceptRule, error) {
	var rule AssetInterceptRule
	values, err := taskInterceptValues(action, kind, pattern, note, enabled)
	if err != nil {
		return rule, err
	}
	values["task_id"] = taskID
	err = s.db.Core.NewInsert().Table("task_intercept_rules").Model(&values).
		Returning(taskInterceptRuleCols).Scan(context.Background(), &rule)
	return rule, err
}

// UpdateTaskInterceptRule replaces the editable fields of a task's rule (scoped
// by task_id so a rule can only be edited through its owning task).
func (s *assetStoreImpl) UpdateTaskInterceptRule(taskID, ruleID int64, action, kind, pattern, note string, enabled bool) (AssetInterceptRule, error) {
	var rule AssetInterceptRule
	values, err := taskInterceptValues(action, kind, pattern, note, enabled)
	if err != nil {
		return rule, err
	}
	err = s.db.Core.NewUpdate().Table("task_intercept_rules").Model(&values).
		Where("id = ? AND task_id = ?", ruleID, taskID).
		Returning(taskInterceptRuleCols).Scan(context.Background(), &rule)
	return rule, err
}

// DeleteTaskInterceptRule removes a task's rule. Returns false if not found.
func (s *assetStoreImpl) DeleteTaskInterceptRule(taskID, ruleID int64) (bool, error) {
	res, err := s.db.Core.NewDelete().Table("task_intercept_rules").
		Where("id = ? AND task_id = ?", ruleID, taskID).Exec(context.Background())
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ToggleTaskInterceptRule flips the enabled state of a task's rule.
func (s *assetStoreImpl) ToggleTaskInterceptRule(taskID, ruleID int64, enabled bool) error {
	_, err := s.db.Core.NewUpdate().Table("task_intercept_rules").
		Set("enabled = ?", enabled).Where("id = ? AND task_id = ?", ruleID, taskID).Exec(context.Background())
	return err
}
