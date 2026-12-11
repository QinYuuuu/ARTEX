package dto

import "time"

type ExplorationNode struct {
	ID           string `json:"id"`
	Type         string `json:"type"` // db Node.Kind
	Payload      string `json:"payload,omitempty"`
	Priority     int    `json:"priority"`
	State        string `json:"state"`
	Origin       string `json:"origin"`
	TS           string `json:"ts"`
	SourceTaskID string `json:"source_task_id,omitempty"`
	Inherited    bool   `json:"inherited,omitempty"`
	DeleteReason string `json:"delete_reason,omitempty"` // 意图假删除(state='deleted')时的删除原因
}

type ExplorationEdge struct {
	Src string `json:"src"`
	Dst string `json:"dst"`
	Rel string `json:"rel"`
}

type ExplorationAsset struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	Label string `json:"label"`
}

type ExplorationTokenTotal struct {
	InputTokens      int `json:"input_tokens"`
	OutputTokens     int `json:"output_tokens"`
	CacheReadTokens  int `json:"cache_read_tokens"`
	CacheWriteTokens int `json:"cache_write_tokens"`
}

type ExplorationWorkerTokens struct {
	Worker           string `json:"worker"`
	InputTokens      int    `json:"input_tokens"`
	OutputTokens     int    `json:"output_tokens"`
	CacheReadTokens  int    `json:"cache_read_tokens"`
	CacheWriteTokens int    `json:"cache_write_tokens"`
}

type ExplorationSessionTokens struct {
	Session          string `json:"session"`
	InputTokens      int    `json:"input_tokens"`
	OutputTokens     int    `json:"output_tokens"`
	CacheReadTokens  int    `json:"cache_read_tokens"`
	CacheWriteTokens int    `json:"cache_write_tokens"`
}

type ExplorationMainSession struct {
	Seq       int       `json:"seq"`
	CreatedAt time.Time `json:"created_at"`
}

type ExplorationNewMainSession struct {
	Seq       int    `json:"seq"`
	CreatedAt string `json:"created_at"`
	Current   int    `json:"current"`
}

// ExplorationTask identifies a resolved in-memory task without exposing its handle.
type ExplorationTask struct {
	Description   string
	SourceTaskIDs []int64
	ID            string
	ExplorationID int64
}
type ExplorationIntentQuery struct {
	Task   string
	Limit  int
	Before int64
	Paged  bool
}
type ExplorationIntentPage struct {
	Items   []ExplorationNode `json:"items"`
	HasMore bool              `json:"has_more"`
	Paged   bool              `json:"-"`
}
type ExplorationGraph struct {
	Nodes []ExplorationNode `json:"nodes"`
	Edges []ExplorationEdge `json:"edges"`
}
type ExplorationNodeQuery struct {
	Task          string
	Page, Size    int
	Kinds, States []string
	Query         string
	Asc           bool
}
type ExplorationNodePage struct {
	Items []ExplorationNode          `json:"items"`
	Total int                        `json:"total"`
	Page  int                        `json:"page"`
	Size  int                        `json:"size"`
	Edges []ExplorationEdge          `json:"edges"`
	Refs  map[string]ExplorationNode `json:"refs"`
	// A pointer preserves absent assets for unresolved tasks and {} for resolved tasks.
	Assets *map[string][]ExplorationAsset `json:"assets,omitempty"`
}
type ExplorationActivityQuery struct {
	Task   string
	Since  int64
	Limit  int
	Intent *int64
}
type ExplorationActivityPage struct {
	Items  []Activity `json:"items"`
	Cursor int64      `json:"cursor"`
}
type ExplorationHistoryQuery struct {
	Task, Session string
	Before        int64
	Limit         int
}
type ExplorationHistoryPage struct {
	Items          []Activity `json:"items"`
	SnapshotCursor int64      `json:"snapshot_cursor"`
	EarliestCursor int64      `json:"earliest_cursor"`
	HasMore        bool       `json:"has_more"`
}
type ExplorationTokens struct {
	Workers  []ExplorationWorkerTokens  `json:"workers"`
	Sessions []ExplorationSessionTokens `json:"sessions"`
	Total    ExplorationTokenTotal      `json:"total"`
}
type ExplorationMainSessions struct {
	Sessions []ExplorationMainSession `json:"sessions"`
	Current  int                      `json:"current"`
}
