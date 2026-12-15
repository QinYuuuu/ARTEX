package dto

import "encoding/json"

// MinPlanHeartbeatSeconds is shared by persisted tasks and the engine timer.
const MinPlanHeartbeatSeconds = 600

// WorkerIntent is the execution input detached from the exploration record.
type WorkerIntent struct {
	ID      int64
	Payload json.RawMessage
}

// TaskInfo holds a task's identity and creation-time configuration. It contains
// only values and is independent of persistence, execution state and clients.
// CreatedAt is Unix seconds; these JSON tags preserve the legacy task payload.
type TaskInfo struct {
	ID                   string `json:"id"`
	ExplorationID        int64  `json:"exploration_id"`
	Description          string `json:"description"`
	Goal                 string `json:"goal"`
	CreatedAt            int64  `json:"created_at"`
	ParentRef            string `json:"parent_ref,omitempty"` // 父任务 id(编排 spawn 记录)
	TimeoutSeconds       int    `json:"timeout_seconds"`
	PlanHeartbeatSeconds int    `json:"plan_heartbeat_seconds"` // planner 心跳触发间隔(秒)
	CoverageEnabled      bool   `json:"coverage_enabled"`       // 资产覆盖度功能开关(创建时定,默认开)
}
