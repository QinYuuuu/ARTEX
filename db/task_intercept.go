package db

import "context"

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
	err := s.core.NewSelect().Table("task_intercept_rules").ColumnExpr(taskInterceptRuleCols).
		Where("task_id = ?", taskID).Order("action", "id").Scan(context.Background(), &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// TaskInterceptRulesSplit loads a task's rules and splits them into block and
// allow sets, for the enforcement gate.
func (s *assetStoreImpl) TaskInterceptRulesSplit(taskID int64) (block, allow []AssetInterceptRule, err error) {
	rules, err := s.ListTaskInterceptRules(taskID)
	if err != nil {
		return nil, nil, err
	}
	for _, r := range rules {
		if r.Action == "allow" {
			allow = append(allow, r)
		} else {
			block = append(block, r)
		}
	}
	return block, allow, nil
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
	err = s.core.NewInsert().Table("task_intercept_rules").Model(&values).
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
	err = s.core.NewUpdate().Table("task_intercept_rules").Model(&values).
		Where("id = ? AND task_id = ?", ruleID, taskID).
		Returning(taskInterceptRuleCols).Scan(context.Background(), &rule)
	return rule, err
}

// DeleteTaskInterceptRule removes a task's rule. Returns false if not found.
func (s *assetStoreImpl) DeleteTaskInterceptRule(taskID, ruleID int64) (bool, error) {
	res, err := s.core.NewDelete().Table("task_intercept_rules").
		Where("id = ? AND task_id = ?", ruleID, taskID).Exec(context.Background())
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ToggleTaskInterceptRule flips the enabled state of a task's rule.
func (s *assetStoreImpl) ToggleTaskInterceptRule(taskID, ruleID int64, enabled bool) error {
	_, err := s.core.NewUpdate().Table("task_intercept_rules").
		Set("enabled = ?", enabled).Where("id = ? AND task_id = ?", ruleID, taskID).Exec(context.Background())
	return err
}
