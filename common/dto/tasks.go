package dto

import "time"

// ---- Task (frontend "Task") ---- created_at as RFC3339, plus a derived status.
type Task struct {
	ID                 string                `json:"id"`
	ExplorationID      int64                 `json:"exploration_id"`
	Name               string                `json:"name"` // 可选任务名称;空=未命名
	CategoryID         *int64                `json:"category_id,omitempty"`
	CategoryName       string                `json:"category_name,omitempty"`
	Pinned             bool                  `json:"pinned"`
	PinnedAt           string                `json:"pinned_at,omitempty"`
	Description        string                `json:"description"`
	Goal               string                `json:"goal"`
	Status             string                `json:"status"` // created | running | paused | done | failed
	CreatedAt          string                `json:"created_at"`
	CreatedUnix        int64                 `json:"created_unix"`       // created_at as unix seconds (for run-duration calc)
	CompletedAt        string                `json:"completed_at"`       // RFC3339 finish time (done/failed); "" if unfinished
	CompletedUnix      int64                 `json:"completed_unix"`     // completed_at as unix seconds (0 if unfinished)
	LastActivity       int64                 `json:"last_activity_unix"` // unix seconds of the last activity (0 if none)
	Paused             bool                  `json:"paused"`
	Queued             bool                  `json:"queued"`
	Tokens             ExplorationTokenTotal `json:"tokens"` // whole-task token consumption
	GoalsTotal         int                   `json:"goals_total"`
	GoalsMet           int                   `json:"goals_met"`
	InFlight           int                   `json:"in_flight"`                // 运行中 Worker 数（state=running 的意图）
	Findings           TaskFindingSeverity   `json:"findings"`                 // 该任务已登记的漏洞数（findings 表，按严重度分档）
	LLMProfileID       *int64                `json:"llm_profile_id,omitempty"` // LLM profile used for this task; nil = default
	LLMProfileIDs      []int64               `json:"llm_profile_ids"`
	ActiveLLMProfileID *int64                `json:"active_llm_profile_id,omitempty"`
	LLMFailoverState   string                `json:"llm_failover_state"`
	LLMFailoverReason  string                `json:"llm_failover_reason,omitempty"`
	SourceTaskIDs      []string              `json:"source_task_ids"`
	ArchiveBlockedBy   string                `json:"archive_blocked_by_task_id,omitempty"`
	CompanyIDs         []int64               `json:"company_ids"`
	CoverageEnabled    bool                  `json:"coverage_enabled"` // 资产覆盖度功能开关(创建时定)
}

// IsTaskTerminal reports whether the stored task status is final.
func IsTaskTerminal(status string) bool {
	return status == "done" || status == "failed" || status == "timeout"
}

// TaskFindingSeverity 是任务列表里按严重度分档的漏洞计数（严重/高/中/低）。
type TaskFindingSeverity struct {
	Critical int `json:"critical"`
	High     int `json:"high"`
	Medium   int `json:"medium"`
	Low      int `json:"low"`
}

// TaskList is the task registry view, with list-only aggregates.
type TaskList struct {
	Tasks  []Task `json:"tasks"`
	Active string `json:"active"`
}

// TaskMetadata holds the committed name and pin time of a live task.
type TaskMetadata struct {
	Name     string
	PinnedAt int64 // Unix seconds, zero when unpinned
}

// TaskMetadataPatch changes only display metadata.
type TaskMetadataPatch struct {
	Name   *string `json:"name"`
	Pinned *bool   `json:"pinned"`
}

// TaskCreate is the transport-independent create-task request. SourceTaskIDs
// stay as raw strings here; the component canonicalizes and validates them.
type TaskCreate struct {
	Name                 string                        `json:"name,omitempty"`
	CategoryID           *int64                        `json:"category_id,omitempty"`
	Description          string                        `json:"description"`
	Goal                 string                        `json:"goal"`
	LLMProfileID         *int64                        `json:"llm_profile_id,omitempty"`
	LLMProfileIDs        []int64                       `json:"llm_profile_ids,omitempty"`
	SourceTaskIDs        []string                      `json:"source_task_ids,omitempty"`
	CompanyIDs           []int64                       `json:"company_ids,omitempty"`
	TimeoutSeconds       int                           `json:"timeout_seconds"`
	PlanHeartbeatSeconds int                           `json:"plan_heartbeat_seconds"`
	SeedFirstIntent      *bool                         `json:"seed_first_intent,omitempty"`
	CoverageEnabled      *bool                         `json:"coverage_enabled,omitempty"`
	InterceptRules       []TaskAssetInterceptRuleInput `json:"intercept_rules,omitempty"`
}

// TaskSpawn contains only the creation options available to the task tool.
type TaskSpawn struct {
	Description          string   `json:"description"`
	Goal                 string   `json:"goal"`
	ParentRef            string   `json:"parent_ref"`
	SourceTaskIDs        []string `json:"source_task_ids"`
	LLMProfileID         int64    `json:"llm_profile_id"`
	TimeoutSeconds       int      `json:"timeout_seconds"`
	PlanHeartbeatSeconds int      `json:"plan_heartbeat_seconds"`
	SeedFirstIntent      bool     `json:"seed_first_intent"`
}

// TaskDeleteOptions controls cleanup of data stored outside the task graph.
type TaskDeleteOptions struct {
	DeleteAssets     bool `json:"delete_assets"`
	DeleteTraffic    bool `json:"delete_traffic"`
	DeleteFiles      bool `json:"delete_files"`
	DeleteFindings   bool `json:"delete_findings"`
	DeleteLLMRecords bool `json:"delete_llm_records"`
}

// TaskDeleteResult makes destructive cleanup auditable to API callers.
type TaskDeleteResult struct {
	Deleted           string `json:"deleted"`
	AssetsDeleted     int64  `json:"assets_deleted"`
	AssetsDetached    int64  `json:"assets_detached"`
	TrafficDeleted    int64  `json:"traffic_deleted"`
	FilesDeleted      bool   `json:"files_deleted"`
	FindingsDeleted   int64  `json:"findings_deleted"`
	LLMRecordsDeleted int64  `json:"llm_records_deleted"`
	CleanupWarning    string `json:"cleanup_warning,omitempty"`
}

// TaskCategory mirrors a task_categories row including its live task count.
type TaskCategory struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	TaskCount int       `json:"task_count"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// TaskCategoryPatch carries a decoded category_id field. Present distinguishes
// an explicit null (clear) from an omitted key (invalid).
type TaskCategoryPatch struct {
	CategoryID *int64
	Present    bool
}

// TaskCategoryBatchInput moves several tasks into one category, or clears it.
type TaskCategoryBatchInput struct {
	TaskIDs    []string
	CategoryID *int64
	Present    bool
}

type TaskCategoryBatchItem struct {
	ID    string `json:"id"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

type TaskCategoryBatchResult struct {
	Items    []TaskCategoryBatchItem `json:"items"`
	Category *TaskCategory           `json:"category"`
}

// TaskControlInput pauses or resumes one task.
type TaskControlInput struct {
	Action string `json:"action"`
}

type TaskControlResult struct {
	ID     string `json:"id"`
	Paused bool   `json:"paused"`
	Queued bool   `json:"queued"`
	Status string `json:"status"`
}

type TaskControlBatchInput struct {
	TaskIDs []string `json:"task_ids"`
	Action  string   `json:"action"`
}

type TaskControlBatchItem struct {
	ID     string `json:"id"`
	OK     bool   `json:"ok"`
	Status string `json:"status,omitempty"`
	Queued bool   `json:"queued,omitempty"`
	Error  string `json:"error,omitempty"`
}

type TaskControlBatchResult struct {
	Items []TaskControlBatchItem `json:"items"`
}

// IntentControlInput controls one worker intent. Mode is cancel-only.
type IntentControlInput struct {
	Action string `json:"action"`
	Reason string `json:"reason"`
	Mode   string `json:"mode"`
}

// IntentCleanup mirrors the hard-delete cascade counts.
type IntentCleanup struct {
	Intents    int64 `json:"intents"`
	Facts      int64 `json:"facts"`
	Findings   int64 `json:"findings"`
	Activities int64 `json:"activities"`
}

type IntentControlResult struct {
	ID      int64          `json:"id"`
	State   string         `json:"state"`
	Deleted *IntentCleanup `json:"deleted,omitempty"`
}

type IntentRerunResult struct {
	ID       string `json:"id"`
	Reopened int64  `json:"reopened"`
	Queued   bool   `json:"queued"`
}

type WorkerMessageInput struct {
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
}

type WorkerMessageResult struct {
	ID        int64  `json:"id"`
	State     string `json:"state"`
	Accepted  bool   `json:"accepted"`
	RequestID string `json:"request_id"`
}
