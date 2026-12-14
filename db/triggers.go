package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/uptrace/bun"
)

// AgentTrigger is one P3 trigger attached to a custom agent. Six trigger
// conditions can be on at once: interval / on_finding / on_goal_met /
// on_task_timeout / on_tool_call / on_task_create. ToolNames scopes the tool-call
// trigger to a non-empty set of tool keys (empty is rejected at the API layer for
// on_tool_call).
type AgentTrigger struct {
	ID                 int64      `json:"id"`
	AgentKey           string     `json:"agent_key"`
	Enabled            bool       `json:"enabled"`
	IntervalSec        int        `json:"interval_sec"`
	OnFinding          bool       `json:"on_finding"`
	OnGoalMet          bool       `json:"on_goal_met"`
	OnTaskTimeout      bool       `json:"on_task_timeout"`
	OnToolCall         bool       `json:"on_tool_call"`
	OnTaskCreate       bool       `json:"on_task_create"`
	IntervalMessage    string     `json:"interval_message"` // 各触发条件的独立用户消息
	FindingMessage     string     `json:"finding_message"`
	GoalMessage        string     `json:"goal_message"`
	TaskTimeoutMessage string     `json:"task_timeout_message"`
	ToolCallMessage    string     `json:"tool_call_message"`
	TaskCreateMessage  string     `json:"task_create_message"`
	ToolNames          []string   `json:"tool_names" bun:"-"` // 选中的工具 key 列表(DB 存 JSON 文本)
	LastFire           *time.Time `json:"last_fire,omitempty"`
}

// TriggerStore owns trigger configuration, scheduler watermarks and event reads.
type TriggerStore interface {
	DeleteTriggersForAgent(agentKey string) error
	ListTriggersFor(agentKey string) ([]*AgentTrigger, error)
	CreateTrigger(t *AgentTrigger) (*AgentTrigger, error)
	UpdateTrigger(t *AgentTrigger) error
	DeleteTrigger(id int64) error

	ListEnabledTriggers() ([]*AgentTrigger, error)
	TouchTriggerFire(id int64) error
	GetSchedState(key string) (string, error)
	SetSchedState(key, value string) error
	NewFindingsSince(lastID int64) ([]TaskEvent, error)
	TimedOutTasksSince(lastID int64) ([]TaskEvent, error)
	NewTasksSince(lastID int64) ([]TaskEvent, error)
	NewToolCallsSince(lastID int64) ([]TaskEvent, error)
	MetGoals() ([]TaskEvent, error)
}

type triggerStore struct{ db bun.IDB }

func NewTriggerStore() TriggerStore {
	d := GetDB()
	if d == nil {
		return nil
	}
	return &triggerStore{db: d.Core}
}

// tool_names is text. Empty lists are stored as "", and malformed legacy
// JSON must not prevent loading the rest of the scheduler configuration.
type triggerRow struct {
	bun.BaseModel `bun:"table:agent_triggers"`
	AgentTrigger
	Names string `bun:"tool_names"`
}

func (r *triggerRow) record() *AgentTrigger {
	r.ToolNames = []string{}
	if r.Names != "" {
		_ = json.Unmarshal([]byte(r.Names), &r.ToolNames)
	}
	return &r.AgentTrigger
}

func newTriggerRow(t *AgentTrigger) (*triggerRow, error) {
	if err := postgresTextError(t.IntervalMessage, t.FindingMessage, t.GoalMessage,
		t.TaskTimeoutMessage, t.ToolCallMessage, t.TaskCreateMessage); err != nil {
		return nil, err
	}
	row := &triggerRow{AgentTrigger: *t}
	row.LastFire = nil // Never scan a returned timestamp into the caller's pointer.
	if len(t.ToolNames) > 0 {
		names, err := json.Marshal(t.ToolNames)
		if err != nil {
			return nil, err
		}
		row.Names = string(names)
	}
	return row, nil
}

func (s *triggerStore) CreateTrigger(t *AgentTrigger) (*AgentTrigger, error) {
	row, err := newTriggerRow(t)
	if err != nil {
		return nil, err
	}
	err = s.db.NewInsert().Model(row).ExcludeColumn("id", "last_fire").
		Returning("id, last_fire").Err(postgresTextError(t.AgentKey)).Scan(context.Background())
	if err != nil {
		return nil, err
	}
	return row.record(), nil
}

// Edits replace all settings, including false and zero values, while preserving
// ownership and the scheduler's last_fire.
func (s *triggerStore) UpdateTrigger(t *AgentTrigger) error {
	row, err := newTriggerRow(t)
	if err != nil {
		return err
	}
	_, err = s.db.NewUpdate().Model(row).ExcludeColumn("id", "agent_key", "last_fire").
		Where("id = ?", t.ID).Exec(context.Background())
	return err
}

func (s *triggerStore) DeleteTrigger(id int64) error {
	_, err := s.db.NewDelete().Table("agent_triggers").Where("id = ?", id).Exec(context.Background())
	return err
}

func (s *triggerStore) DeleteTriggersForAgent(agentKey string) error {
	_, err := s.db.NewDelete().Table("agent_triggers").Where("agent_key = ?", agentKey).
		Err(postgresTextError(agentKey)).Exec(context.Background())
	return err
}

func (s *triggerStore) ListTriggersFor(agentKey string) ([]*AgentTrigger, error) {
	return listTriggers(s.db.NewSelect().Where("agent_key = ?", agentKey).Err(postgresTextError(agentKey)))
}

func (s *triggerStore) ListEnabledTriggers() ([]*AgentTrigger, error) {
	return listTriggers(s.db.NewSelect().Where("enabled"))
}

func listTriggers(q *bun.SelectQuery) ([]*AgentTrigger, error) {
	var rows []triggerRow
	if err := q.Model(&rows).Order("id").Scan(context.Background()); err != nil {
		return nil, err
	}
	out := make([]*AgentTrigger, len(rows))
	for i := range rows {
		out[i] = rows[i].record()
	}
	return out, nil
}

func (s *triggerStore) TouchTriggerFire(id int64) error {
	_, err := s.db.NewUpdate().Table("agent_triggers").Set("last_fire = now()").
		Where("id = ?", id).Exec(context.Background())
	return err
}

func (s *triggerStore) GetSchedState(key string) (string, error) {
	var value string
	err := s.db.NewSelect().Table("scheduler_state").Column("value").
		Where("key = ?", key).Err(postgresTextError(key)).Scan(context.Background(), &value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return value, err
}

func (s *triggerStore) SetSchedState(key, value string) error {
	row := map[string]any{"key": key, "value": value}
	_, err := s.db.NewInsert().Table("scheduler_state").Model(&row).
		On("CONFLICT (key) DO UPDATE").Set("value = EXCLUDED.value").
		Err(postgresTextError(key, value)).Exec(context.Background())
	return err
}

// TaskEvent is a finding/goal event carrying the owning task's info, used to
// compose the trigger message context.
type TaskEvent struct {
	NodeID     int64  `json:"node_id"`
	TaskID     int64  `json:"task_id"`
	TaskDesc   string `json:"task_description"`
	TaskGoal   string `json:"task_goal"`
	Summary    string `json:"summary"`     // finding summary / goal text
	VulnClass  string `json:"vulnclass"`   // finding only
	Severity   string `json:"severity"`    // finding only
	Tool       string `json:"tool"`        // tool-call only: tool name
	ToolInput  string `json:"tool_input"`  // tool-call only: 入参(JSON 文本)
	ToolOutput string `json:"tool_output"` // tool-call only: 返回内容
	ToolIsErr  bool   `json:"tool_is_err"` // tool-call only: 工具返回是否为错误
}

func (s *triggerStore) liveTasks() *bun.SelectQuery {
	return s.db.NewSelect().TableExpr("tasks AS t").
		ColumnExpr("t.id AS task_id, t.description AS task_desc, t.goal AS task_goal").
		Where("t.deleted_at IS NULL")
}

func (s *triggerStore) nodeEvents() *bun.SelectQuery {
	return s.liveTasks().Join("JOIN exploration_nodes AS n ON n.exploration_id = t.exploration_id").
		ColumnExpr("n.id AS node_id, n.payload").Order("n.id")
}

func (s *triggerStore) NewFindingsSince(lastID int64) ([]TaskEvent, error) {
	q := s.nodeEvents().Where("n.kind = 'finding'").Where("n.id > ?", lastID)
	return scanNodeEvents(q, func(e *TaskEvent, payload []byte) {
		var p struct{ Summary, Vulnclass, Severity string }
		_ = json.Unmarshal(payload, &p)
		e.Summary, e.VulnClass, e.Severity = p.Summary, p.Vulnclass, p.Severity
	})
}

// An older goal can become met later, so the scheduler keeps a fired set.
func (s *triggerStore) MetGoals() ([]TaskEvent, error) {
	q := s.nodeEvents().Where("n.kind = 'goal'").Where("n.state = 'met'")
	return scanNodeEvents(q, func(e *TaskEvent, payload []byte) {
		var p struct{ Text, Summary string }
		_ = json.Unmarshal(payload, &p)
		e.Summary = p.Text
		if e.Summary == "" {
			e.Summary = p.Summary
		}
	})
}

func scanNodeEvents(q *bun.SelectQuery, decode func(*TaskEvent, []byte)) ([]TaskEvent, error) {
	rows, err := q.Rows(context.Background())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TaskEvent{}
	for rows.Next() {
		var e TaskEvent
		var payload []byte
		if err := rows.Scan(&e.TaskID, &e.TaskDesc, &e.TaskGoal, &e.NodeID, &payload); err != nil {
			return nil, err
		}
		decode(&e, payload)
		out = append(out, e)
	}
	return out, rows.Err()
}

// For task-level events the task ID also serves as the scheduler watermark.
func (s *triggerStore) taskEvents(lastID int64) *bun.SelectQuery {
	return s.liveTasks().ColumnExpr("t.id AS node_id, t.goal AS summary").
		Where("t.id > ?", lastID).Order("t.id")
}

func (s *triggerStore) TimedOutTasksSince(lastID int64) ([]TaskEvent, error) {
	return scanTaskEvents(s.taskEvents(lastID).Where("t.status = 'timeout'"))
}

func (s *triggerStore) NewTasksSince(lastID int64) ([]TaskEvent, error) {
	return scanTaskEvents(s.taskEvents(lastID))
}

// Drive the watermark from completed calls, even if no input row survives.
// A tool_use_id is only meaningful within the same exploration.
func (s *triggerStore) NewToolCallsSince(lastID int64) ([]TaskEvent, error) {
	q := s.liveTasks().Join("JOIN activity AS r ON r.exploration_id = t.exploration_id").
		Join("LEFT JOIN activity AS u ON u.exploration_id = r.exploration_id AND u.tool_use_id = r.tool_use_id AND u.kind = 'tool_use'").
		ColumnExpr("r.id AS node_id, r.tool, COALESCE(u.detail,'') AS tool_input, COALESCE(r.detail,'') AS tool_output, r.is_error AS tool_is_err").
		Where("r.kind = 'tool_result'").Where("r.id > ?", lastID).Where("r.tool <> ''").Order("r.id")
	return scanTaskEvents(q)
}

func scanTaskEvents(q *bun.SelectQuery) ([]TaskEvent, error) {
	out := []TaskEvent{}
	if err := q.Scan(context.Background(), &out); err != nil {
		return nil, err
	}
	return out, nil
}
