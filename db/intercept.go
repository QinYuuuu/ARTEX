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

	"github.com/Autumn-27/artex/common/dto"
	"github.com/uptrace/bun"
)

// InterceptRule is one row of intercept_rules.
type InterceptRule struct {
	ID             int64     `json:"id"`
	Name           string    `json:"name"`
	Enabled        bool      `json:"enabled"`
	Priority       int       `json:"priority"`
	MatchTarget    string    `json:"match_target"`
	MatchType      string    `json:"match_type"`
	Pattern        string    `json:"pattern"`
	Action         string    `json:"action"`
	Message        string    `json:"message"`
	TimeoutEnabled bool      `json:"timeout_enabled"`
	TimeoutSeconds int       `json:"timeout_seconds"`
	TimeoutAction  string    `json:"timeout_action"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// InterceptPending is one row of intercept_pending.
type InterceptPending struct {
	ID             int64           `json:"id"`
	RuleID         *int64          `json:"rule_id"`
	ConversationID *int64          `json:"conversation_id"`
	TaskID         *string         `json:"task_id"`
	AgentName      string          `json:"agent_name"`
	ToolName       string          `json:"tool_name"`
	ToolInput      json.RawMessage `json:"tool_input"`
	Status         string          `json:"status"`
	DecisionSource string          `json:"decision_source"`
	Reason         string          `json:"reason"` // 规则 message 或模型判定理由(前缀 [模型])
	DecidedAt      *time.Time      `json:"decided_at"`
	CreatedAt      time.Time       `json:"created_at"`
}

const interceptRuleCols = `id, name, enabled, priority, match_target, match_type, pattern, action, message, timeout_enabled, timeout_seconds, timeout_action, created_at, updated_at`

func interceptRuleValues(name, matchTarget, matchType, pattern, action, message string, priority int, enabled, timeoutEnabled bool, timeoutSeconds int, timeoutAction string) (map[string]any, error) {
	if err := postgresTextError(name, matchTarget, matchType, pattern, action, message, timeoutAction); err != nil {
		return nil, err
	}
	return map[string]any{
		"name": name, "enabled": enabled, "priority": priority, "match_target": matchTarget, "match_type": matchType,
		"pattern": pattern, "action": action, "message": message, "timeout_enabled": timeoutEnabled,
		"timeout_seconds": timeoutSeconds, "timeout_action": timeoutAction,
	}, nil
}

// ListInterceptRules returns all rules ordered by priority DESC then id.
func (d *DB) ListInterceptRules() ([]InterceptRule, error) {
	var out []InterceptRule
	err := d.Core.NewSelect().Table("intercept_rules").ColumnExpr(interceptRuleCols).Order("priority DESC", "id").Scan(context.Background(), &out)
	return out, err
}

// CreateInterceptRule inserts a new rule.
func (d *DB) CreateInterceptRule(name, matchTarget, matchType, pattern, action, message string, priority int, enabled bool, timeoutEnabled bool, timeoutSeconds int, timeoutAction string) (InterceptRule, error) {
	var rule InterceptRule
	values, err := interceptRuleValues(name, matchTarget, matchType, pattern, action, message, priority, enabled, timeoutEnabled, timeoutSeconds, timeoutAction)
	if err != nil {
		return rule, err
	}
	err = d.Core.NewInsert().Table("intercept_rules").Model(&values).
		Returning(interceptRuleCols).Scan(context.Background(), &rule)
	return rule, err
}

// UpdateInterceptRule replaces all editable fields of an existing rule.
func (d *DB) UpdateInterceptRule(id int64, name, matchTarget, matchType, pattern, action, message string, priority int, enabled bool, timeoutEnabled bool, timeoutSeconds int, timeoutAction string) (InterceptRule, error) {
	var rule InterceptRule
	values, err := interceptRuleValues(name, matchTarget, matchType, pattern, action, message, priority, enabled, timeoutEnabled, timeoutSeconds, timeoutAction)
	if err != nil {
		return rule, err
	}
	err = d.Core.NewUpdate().Table("intercept_rules").Model(&values).Where("id = ?", id).
		Returning(interceptRuleCols).Scan(context.Background(), &rule)
	return rule, err
}

// DeleteInterceptRule removes a rule.
func (d *DB) DeleteInterceptRule(id int64) error {
	_, err := d.Core.NewDelete().Table("intercept_rules").Where("id = ?", id).Exec(context.Background())
	return err
}

// ToggleInterceptRule flips the enabled state of a rule.
func (d *DB) ToggleInterceptRule(id int64, enabled bool) error {
	_, err := d.Core.NewUpdate().Table("intercept_rules").Set("enabled = ?", enabled).Where("id = ?", id).Exec(context.Background())
	return err
}

// CreateInterceptPending inserts a pending approval record and returns its ID.
// convID == 0 → conversation_id stored as NULL (background task).
// taskID == "" → task_id stored as NULL.
func (d *DB) CreateInterceptPending(ruleID, convID int64, taskID, agentName, toolName string, input []byte, reason string, audits ...*InterceptAudit) (int64, error) {
	return d.insertIntercept(ruleID, convID, taskID, agentName, toolName, input, nil, reason, audits)
}

// DecideInterceptPending updates a pending record's status (allowed/denied/timeout).
func (d *DB) DecideInterceptPending(id int64, status string) error {
	_, err := d.Core.NewUpdate().Table("intercept_pending").Set("status = ?", status).Set("decided_at = now()").
		Where("id = ?", id).Err(postgresTextError(status)).Exec(context.Background())
	return err
}

// CreateDecidedIntercept inserts an intercept_pending row ALREADY in a final state
// (status = 'allowed' | 'denied'), decided_at stamped now. Used to log allow/deny
// rule matches for observability — they don't block and need no user action, so unlike
// CreateInterceptPending (which starts 'pending') this records the outcome directly.
func (d *DB) CreateDecidedIntercept(ruleID, convID int64, taskID, agentName, toolName string, input []byte, status, reason string, audits ...*InterceptAudit) (int64, error) {
	return d.insertIntercept(ruleID, convID, taskID, agentName, toolName, input, &status, reason, audits)
}

func (d *DB) insertIntercept(ruleID, convID int64, taskID, agentName, toolName string, input []byte, status *string, reason string, audits []*InterceptAudit) (int64, error) {
	raw := string(input)
	if raw == "" {
		raw = "{}"
	}
	if err := postgresTextError(taskID, agentName, toolName, raw, reason); err != nil {
		return 0, err
	}
	values := map[string]any{
		"rule_id": bun.NullZero(ruleID), "conversation_id": bun.NullZero(convID), "task_id": bun.NullZero(taskID),
		"agent_name": agentName, "tool_name": toolName, "tool_input": raw, "reason": reason,
		"decision_source": interceptSource(ruleID, reason), "audit": firstAudit(audits),
	}
	if status != nil {
		if err := postgresTextError(*status); err != nil {
			return 0, err
		}
		values["status"] = *status
		values["decided_at"] = bun.Safe("now()")
	}
	var id int64
	err := d.Core.NewInsert().Table("intercept_pending").Model(&values).Returning("id").Scan(context.Background(), &id)
	return id, err
}

const interceptPendingCols = `id, rule_id, conversation_id, task_id, agent_name, tool_name, tool_input, status, reason, decided_at, created_at, decision_source`

func (d *DB) intercepts() *bun.SelectQuery {
	return d.Core.NewSelect().Table("intercept_pending").ColumnExpr(interceptPendingCols)
}

// ListPendingIntercepts returns all unresolved approval requests, newest first.
func (d *DB) ListPendingIntercepts() ([]InterceptPending, error) {
	var out []InterceptPending
	err := d.intercepts().Where("status = 'pending'").Order("created_at DESC").Scan(context.Background(), &out)
	return out, err
}

// GetInterceptPending returns one pending record (nil if absent).
func (d *DB) GetInterceptPending(id int64) (*InterceptPending, error) {
	var p InterceptPending
	err := d.intercepts().Where("id = ?", id).Scan(context.Background(), &p)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &p, err
}

// InterceptApprovalRow is intercept_pending enriched with conversation and rule info.
type InterceptApprovalRow struct {
	InterceptPending
	ConvTitle    string `json:"conv_title"`
	ConvAgentKey string `json:"conv_agent_key"`
	RuleName     string `json:"rule_name"`
}

// Keep legacy rows without decision_source consistent with their displayed source.
const approvalDecisionSource = `COALESCE(NULLIF(ip.decision_source,''), CASE
 WHEN ip.rule_id IS NOT NULL THEN 'rule'
 WHEN ip.reason LIKE '[模型]%' THEN 'model' ELSE 'unknown' END)`

const approvalRowColumns = `ip.id, ip.rule_id, ip.conversation_id, ip.task_id, ip.agent_name,
       ip.tool_name, ip.tool_input, ip.status, ip.reason, ip.decided_at, ip.created_at, ` + approvalDecisionSource + ` AS decision_source,
       COALESCE(c.title,'') AS conv_title,
       COALESCE(c.agent_key,'') AS conv_agent_key,
       COALESCE(ir.name,'') AS rule_name`

func (d *DB) approvals() *bun.SelectQuery {
	return d.Core.NewSelect().TableExpr("intercept_pending AS ip")
}

func approvalDetails(q *bun.SelectQuery) *bun.SelectQuery {
	return q.ColumnExpr(approvalRowColumns).
		Join("LEFT JOIN conversations AS c ON c.id = ip.conversation_id").
		Join("LEFT JOIN intercept_rules AS ir ON ir.id = ip.rule_id")
}

func interceptSource(ruleID int64, reason string) string {
	if ruleID != 0 {
		return "rule"
	}
	if strings.HasPrefix(reason, "[模型]") {
		return "model"
	}
	return "unknown"
}

func firstAudit(audits []*InterceptAudit) any {
	if len(audits) == 0 || audits[0] == nil {
		return nil
	}
	raw, err := json.Marshal(audits[0])
	if err != nil {
		return nil
	}
	return string(raw)
}

// ListAllIntercepts returns up to limit intercept_pending rows (newest first)
// joined with conversation and rule info.
func (d *DB) ListAllIntercepts(limit int) ([]InterceptApprovalRow, error) {
	var out []InterceptApprovalRow
	if limit == 0 {
		return nil, nil
	}
	if limit < 0 {
		return nil, errors.New("LIMIT must not be negative")
	}
	err := approvalDetails(d.approvals()).Order("ip.created_at DESC").Limit(limit).Scan(context.Background(), &out)
	return out, err
}

// InterceptApprovalFilter combines exact status and decision-source filters.
// Empty fields include all values.
type InterceptApprovalFilter struct {
	Status         string
	DecisionSource string
}

// ListAllInterceptsPage returns one 1-based page and the total matching count.
func (d *DB) ListAllInterceptsPage(page, size int, filter InterceptApprovalFilter) ([]InterceptApprovalRow, int, error) {
	return d.listInterceptsPage("", page, size, filter)
}

// ListTaskIntercepts returns all intercept_pending rows for a specific task (newest first).
func (d *DB) ListTaskIntercepts(taskID string) ([]InterceptApprovalRow, error) {
	var out []InterceptApprovalRow
	err := approvalDetails(d.approvals()).Where("ip.task_id = ?", taskID).Err(postgresTextError(taskID)).
		Order("ip.created_at DESC").Scan(context.Background(), &out)
	return out, err
}

// ListTaskInterceptsPage is the paginated variant of ListTaskIntercepts.
func (d *DB) ListTaskInterceptsPage(taskID string, page, size int, filter InterceptApprovalFilter) ([]InterceptApprovalRow, int, error) {
	return d.listInterceptsPage(taskID, page, size, filter)
}

func (d *DB) listInterceptsPage(taskID string, page, size int, filter InterceptApprovalFilter) ([]InterceptApprovalRow, int, error) {
	if page < 1 {
		page = 1
	}
	if size <= 0 {
		size = 20
	}
	if size > 100 {
		size = 100
	}
	offset := (page - 1) * size

	if err := postgresTextError(taskID, filter.Status, filter.DecisionSource); err != nil {
		return nil, 0, err
	}
	ctx := context.Background()
	q := d.approvals()
	if taskID != "" {
		q.Where("ip.task_id = ?", taskID)
	}
	if filter.Status != "" {
		q.Where("ip.status = ?", filter.Status)
	}
	if filter.DecisionSource != "" {
		q.Where(approvalDecisionSource+" = ?", filter.DecisionSource)
	}
	total, err := q.Count(ctx)
	if err != nil {
		return nil, 0, err
	}
	out := []InterceptApprovalRow{}
	if offset >= total {
		return out, total, nil
	}
	err = approvalDetails(q).Order("ip.created_at DESC", "ip.id DESC").Limit(size).Offset(offset).Scan(ctx, &out)
	if err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// InterceptStore borrows the owner's pool and reuses the authoritative queries.
type InterceptStore interface {
	ActiveInterceptProfileID() (int64, error)
	CreateInterceptPending(ruleID, convID int64, taskID, agentName, toolName string, input []byte, reason string, audits ...*InterceptAudit) (int64, error)
	CreateDecidedIntercept(ruleID, convID int64, taskID, agentName, toolName string, input []byte, status, reason string, audits ...*InterceptAudit) (int64, error)
	ResolveIntercept(id int64, status, action, reason string) (bool, error)
	CompleteIntercept(id int64, runID, toolUseID, status, output string, truncated bool) error
	AppendConvActivity(convID int64, a Activity) (int64, error)
	ListInterceptRules() ([]InterceptRule, error)
	CreateInterceptRule(name, matchTarget, matchType, pattern, action, message string, priority int, enabled bool, timeoutEnabled bool, timeoutSeconds int, timeoutAction string) (InterceptRule, error)
	UpdateInterceptRule(id int64, name, matchTarget, matchType, pattern, action, message string, priority int, enabled bool, timeoutEnabled bool, timeoutSeconds int, timeoutAction string) (InterceptRule, error)
	DeleteInterceptRule(id int64) error
	ToggleInterceptRule(id int64, enabled bool) error
	ListPendingIntercepts() ([]InterceptPending, error)
	GetInterceptPending(id int64) (*InterceptPending, error)
	ListTaskIntercepts(taskID string) ([]InterceptApprovalRow, error)
	ListTaskInterceptsPage(taskID string, page, size int, filter InterceptApprovalFilter) ([]InterceptApprovalRow, int, error)
	ListAllIntercepts(limit int) ([]InterceptApprovalRow, error)
	ListAllInterceptsPage(page, size int, filter InterceptApprovalFilter) ([]InterceptApprovalRow, int, error)
	GetInterceptDetail(id int64) (*InterceptDetail, error)
	GetInterceptExecution(id int64) (*InterceptExecution, error)
	JudgeUsageStats(days int) (JudgeUsage, error)
	ConversationExists(int64) (bool, error)
}
type interceptStore struct{ db *DB }

// NewInterceptStore borrows the initialized shared connection.
func NewInterceptStore() InterceptStore {
	pg := GetDB()
	if pg == nil {
		return nil
	}
	return NewInterceptStoreWithDB(pg)
}

func NewInterceptStoreWithDB(d *DB) InterceptStore { return &interceptStore{db: d} }
func (s *interceptStore) ListInterceptRules() ([]InterceptRule, error) {
	return s.db.ListInterceptRules()
}
func (s *interceptStore) CreateInterceptRule(name, matchTarget, matchType, pattern, action, message string, priority int, enabled bool, timeoutEnabled bool, timeoutSeconds int, timeoutAction string) (InterceptRule, error) {
	return s.db.CreateInterceptRule(name, matchTarget, matchType, pattern, action, message, priority, enabled, timeoutEnabled, timeoutSeconds, timeoutAction)
}
func (s *interceptStore) UpdateInterceptRule(id int64, name, matchTarget, matchType, pattern, action, message string, priority int, enabled bool, timeoutEnabled bool, timeoutSeconds int, timeoutAction string) (InterceptRule, error) {
	return s.db.UpdateInterceptRule(id, name, matchTarget, matchType, pattern, action, message, priority, enabled, timeoutEnabled, timeoutSeconds, timeoutAction)
}
func (s *interceptStore) DeleteInterceptRule(id int64) error { return s.db.DeleteInterceptRule(id) }
func (s *interceptStore) ToggleInterceptRule(id int64, enabled bool) error {
	return s.db.ToggleInterceptRule(id, enabled)
}
func (s *interceptStore) ListPendingIntercepts() ([]InterceptPending, error) {
	return s.db.ListPendingIntercepts()
}
func (s *interceptStore) GetInterceptPending(id int64) (*InterceptPending, error) {
	return s.db.GetInterceptPending(id)
}
func (s *interceptStore) ListTaskIntercepts(taskID string) ([]InterceptApprovalRow, error) {
	return s.db.ListTaskIntercepts(taskID)
}
func (s *interceptStore) ListTaskInterceptsPage(taskID string, page, size int, filter InterceptApprovalFilter) ([]InterceptApprovalRow, int, error) {
	return s.db.ListTaskInterceptsPage(taskID, page, size, filter)
}
func (s *interceptStore) ListAllIntercepts(limit int) ([]InterceptApprovalRow, error) {
	return s.db.ListAllIntercepts(limit)
}
func (s *interceptStore) ListAllInterceptsPage(page, size int, filter InterceptApprovalFilter) ([]InterceptApprovalRow, int, error) {
	return s.db.ListAllInterceptsPage(page, size, filter)
}
func (s *interceptStore) GetInterceptDetail(id int64) (*InterceptDetail, error) {
	return s.db.GetInterceptDetail(id)
}
func (s *interceptStore) GetInterceptExecution(id int64) (*InterceptExecution, error) {
	return s.db.GetInterceptExecution(id)
}
func (s *interceptStore) JudgeUsageStats(days int) (JudgeUsage, error) {
	return s.db.JudgeUsageStats(days)
}
func (s *interceptStore) ConversationExists(id int64) (bool, error) {
	c, err := s.db.GetConversation(id)
	return c != nil, err
}

func (s *interceptStore) CreateInterceptPending(ruleID, convID int64, taskID, agentName, toolName string, input []byte, reason string, audits ...*InterceptAudit) (int64, error) {
	return s.db.CreateInterceptPending(ruleID, convID, taskID, agentName, toolName, input, reason, audits...)
}

func (s *interceptStore) CreateDecidedIntercept(ruleID, convID int64, taskID, agentName, toolName string, input []byte, status, reason string, audits ...*InterceptAudit) (int64, error) {
	return s.db.CreateDecidedIntercept(ruleID, convID, taskID, agentName, toolName, input, status, reason, audits...)
}

func (s *interceptStore) ResolveIntercept(id int64, status, action, reason string) (bool, error) {
	return s.db.ResolveIntercept(id, status, action, reason)
}

func (s *interceptStore) CompleteIntercept(id int64, runID, toolUseID, status, output string, truncated bool) error {
	return s.db.CompleteIntercept(id, runID, toolUseID, status, output, truncated)
}

func (s *interceptStore) AppendConvActivity(convID int64, a Activity) (int64, error) {
	return s.db.AppendConvActivity(convID, a)
}

// ActiveInterceptProfileID reads the default model without exposing its credentials.
func (s *interceptStore) ActiveInterceptProfileID() (int64, error) {
	p, err := s.db.ActiveProfile()
	if err != nil || p == nil {
		return 0, err
	}
	return p.ID, nil
}

// InterceptContextEntry is a bounded, recorded session event, not model reasoning.
type InterceptContextEntry = dto.InterceptContextEntry

// InterceptAudit is captured at review time. It is deliberately excluded from
// polling/list responses; old rows have no audit instead of reconstructed data.
type InterceptAudit = dto.InterceptAudit

type InterceptDetail struct {
	InterceptApprovalRow
	Audit *InterceptAudit `json:"audit"`
}

func (d *DB) GetInterceptDetail(id int64) (*InterceptDetail, error) {
	var out InterceptDetail
	err := approvalDetails(d.approvals()).Column("ip.audit").Where("ip.id = ?", id).Scan(context.Background(), &out)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ResolveIntercept atomically settles a pending request. A timeout cannot
// overwrite a human decision and repeat decisions cannot rewrite history.
func (d *DB) ResolveIntercept(id int64, status, action, reason string) (bool, error) {
	execution := "not_executed"
	if action == "allow" {
		execution = "awaiting_result"
	}
	patch, err := json.Marshal(map[string]any{
		"effective_action": action, "decision_reason": reason, "execution_status": execution,
	})
	if err != nil {
		return false, err
	}
	r, err := d.Core.NewUpdate().Table("intercept_pending").Set("status = ?", status).Set("decided_at = now()").
		Set(`audit = CASE WHEN audit IS NULL THEN NULL ELSE audit || ?::jsonb ||
 CASE WHEN ? = 'allow' AND audit->>'correlation' IS DISTINCT FROM 'exact'
 THEN '{"execution_status":"unknown"}'::jsonb ELSE '{}'::jsonb END END`, string(patch), action).
		Where("id = ?", id).Where("status = 'pending'").Err(postgresTextError(status, action)).Exec(context.Background())

	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n == 1, err
}

// CompleteIntercept only updates the exact recorded call after it was allowed.
// A blocked tool_result must never be presented as a failed execution.
func (d *DB) CompleteIntercept(id int64, runID, toolUseID, status, output string, truncated bool) error {
	patch, err := json.Marshal(map[string]any{
		"execution_status": status, "output": output, "output_truncated": truncated,
		"execution_ended_at": time.Now().UTC(),
	})
	if err != nil {
		return err
	}
	_, err = d.Core.NewUpdate().Table("intercept_pending").Set("audit = audit || ?::jsonb", string(patch)).
		Where("id = ?", id).Where("audit->>'run_id' = ?", runID).Where("audit->>'tool_use_id' = ?", toolUseID).
		Where("audit->>'effective_action' = 'allow'").Where("audit->>'execution_status' = 'awaiting_result'").
		Err(postgresTextError(runID, toolUseID)).Exec(context.Background())
	return err
}

var ErrInterceptTaskDeleted = errors.New("任务已被删除或归档")
var ErrInterceptSessionDeleted = errors.New("对应会话或执行记录已被删除或不存在")

var ErrInterceptExecutionUnavailable = errors.New("未找到可唯一关联的原始工具调用；记录可能已删除，或旧审批没有保存关联 ID")

// InterceptExecution is a navigation target read from original activity rows.
// It is not model context and never falls back to matching command text.
type InterceptExecution struct {
	ConversationID *int64     `json:"conversation_id,omitempty"`
	TaskID         *string    `json:"task_id,omitempty"`
	Session        string     `json:"session"`
	Seq            int64      `json:"seq"`
	Items          []Activity `json:"-"`
}

func (d *DB) GetInterceptExecution(id int64) (*InterceptExecution, error) {
	approval, err := d.GetInterceptDetail(id)
	if err != nil || approval == nil {
		return nil, err
	}
	audit := approval.Audit
	if audit == nil || audit.Correlation != "exact" || audit.ToolUseID == "" {
		return nil, ErrInterceptExecutionUnavailable
	}
	ctx := context.Background()
	q := d.Core.NewSelect().Column("id", "worker", "kind", "tool", "tool_use_id", "is_error", "summary", "created_at")
	if approval.ConversationID != nil {
		q.Table("conversation_activities").Where("conversation_id = ?", *approval.ConversationID)
	} else if approval.TaskID != nil {
		taskID, parseErr := strconv.ParseInt(*approval.TaskID, 10, 64)
		if parseErr != nil || taskID <= 0 {
			return nil, ErrInterceptExecutionUnavailable
		}
		task := d.Core.NewSelect().Table("tasks").Column("exploration_id").Where("id = ?", taskID).
			Where("archived_at IS NULL").Where("deleted_at IS NULL")
		exists, err := task.Exists(ctx)
		if err != nil {
			return nil, err
		}
		if !exists {
			return nil, ErrInterceptTaskDeleted
		}
		q.Table("activity").Column("node_id", "main_seg").Where("exploration_id = (?)", task)
	} else {
		return nil, ErrInterceptExecutionUnavailable
	}
	// Three matches suffice to detect duplicate IDs without loading a transcript.
	out := &InterceptExecution{ConversationID: approval.ConversationID, TaskID: approval.TaskID}
	err = q.Where("tool_use_id = ?", audit.ToolUseID).Where("kind IN ('tool_use','tool_result')").
		Order("id").Limit(3).Scan(ctx, &out.Items)
	if err != nil {
		return nil, err
	}

	if len(out.Items) == 0 {
		return nil, ErrInterceptSessionDeleted
	}
	if len(out.Items) > 2 {
		return nil, ErrInterceptExecutionUnavailable
	}
	call := out.Items[0]
	if call.Kind != "tool_use" || call.Tool != approval.ToolName {
		return nil, ErrInterceptExecutionUnavailable
	}
	if len(out.Items) == 2 {
		result := out.Items[1]
		if result.Kind != "tool_result" || result.Worker != call.Worker || (result.Tool != "" && result.Tool != call.Tool) || !sameOptionalInt64(call.NodeID, result.NodeID) || !sameMainSegment(call.MainSeg, result.MainSeg) {
			return nil, ErrInterceptExecutionUnavailable
		}
	}
	out.Seq = call.ID
	if approval.ConversationID == nil {
		switch {
		case call.Worker == "mainagent":
			seg := 0
			if call.MainSeg != nil {
				seg = *call.MainSeg
			}
			out.Session = fmt.Sprintf("main:%d", seg)
		case call.Worker == "planner":
			out.Session = "plan"
		case call.NodeID != nil:
			out.Session = fmt.Sprintf("intent:%d", *call.NodeID)
		default:
			return nil, ErrInterceptExecutionUnavailable
		}
	}
	return out, nil
}

func sameOptionalInt64(a, b *int64) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}
func sameMainSegment(a, b *int) bool {
	av, bv := 0, 0
	if a != nil {
		av = *a
	}
	if b != nil {
		bv = *b
	}
	return av == bv
}
