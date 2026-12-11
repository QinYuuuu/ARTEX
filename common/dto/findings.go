package dto

import (
	"encoding/json"
	"time"
)

type Finding struct {
	TrafficCount          int                     `json:"traffic_count"`
	EvidenceVersion       int64                   `json:"evidence_version"`
	ReportEvidenceVersion int64                   `json:"report_evidence_version"`
	ReportStale           bool                    `json:"report_stale"`
	TrafficBindings       []FindingTrafficBinding `json:"traffic_bindings,omitempty"`

	ID        string `json:"id"`
	FindingID string `json:"finding_id,omitempty"` // standalone findings-table id — the handle for status updates
	VulnClass string `json:"vulnclass"`
	Name      string `json:"name,omitempty"` // 漏洞名称;为空时前端回退展示 vulnclass
	Severity  string `json:"severity"`       // critical | high | medium | low
	Status    string `json:"status"`         // pending | in_progress | confirmed | resolved | fixed | false_positive | ignored | duplicate | risk_accepted
	Summary   string `json:"summary"`
	Evidence  string `json:"evidence"`
	Report    string `json:"report,omitempty"` // 详细报告(Markdown);仅详情接口返回,列表为空

	IntentID        string             `json:"intent_id,omitempty"`
	ParamID         string             `json:"param_id,omitempty"`
	TaskID          string             `json:"task_id,omitempty"`
	TaskDescription string             `json:"task_description,omitempty"`
	SourceTaskID    string             `json:"source_task_id,omitempty"`
	Inherited       bool               `json:"inherited,omitempty"`
	Assets          []ExplorationAsset `json:"assets,omitempty"`
	TS              string             `json:"ts"`
}

type TrafficRef struct {
	TrafficID string `json:"traffic_id"`
	Role      string `json:"role"`
	Note      string `json:"note"`
}

type TrafficEvidenceSnapshot struct {
	ID              string    `json:"id"`
	SourceTrafficID string    `json:"source_traffic_id"`
	CapturedAt      int64     `json:"captured_at"`
	URL             string    `json:"url"`
	Method          string    `json:"method"`
	Status          int       `json:"status"`
	ContentType     string    `json:"content_type"`
	ReqHead         string    `json:"req_head,omitempty"`
	RespHead        string    `json:"resp_head,omitempty"`
	ReqHash         string    `json:"req_hash"`
	RespHash        string    `json:"resp_hash"`
	ReqLen          int64     `json:"req_len"`
	RespLen         int64     `json:"resp_len"`
	CreatedAt       time.Time `json:"created_at"`
}

type FindingTrafficBinding struct {
	ID         int64                   `json:"id,string"`
	FindingID  int64                   `json:"finding_id,string"`
	SnapshotID string                  `json:"snapshot_id"`
	Role       string                  `json:"role"`
	Note       string                  `json:"note"`
	Position   int                     `json:"position"`
	CreatedAt  time.Time               `json:"created_at"`
	Snapshot   TrafficEvidenceSnapshot `json:"snapshot"`
}

type FindingTraffic struct {
	FindingID     int64                   `json:"finding_id,string"`
	Version       int64                   `json:"version"`
	ReportVersion int64                   `json:"report_version"`
	Bindings      []FindingTrafficBinding `json:"bindings"`
}

type FindingGroup struct {
	TaskID          *int64    `json:"task_id"`
	TaskName        string    `json:"task_name"` // 可选任务名称;空=未命名
	TaskDescription string    `json:"task_description"`
	TaskStatus      string    `json:"task_status"`
	Count           int       `json:"count"`
	Critical        int       `json:"critical"`
	High            int       `json:"high"`
	Medium          int       `json:"medium"`
	Low             int       `json:"low"`
	LastFoundAt     time.Time `json:"last_found_at"`
}

type FindingStats struct {
	Total       int                 `json:"total"`
	Pending     int                 `json:"pending"`
	Critical    int                 `json:"critical"`
	High        int                 `json:"high"`
	Medium      int                 `json:"medium"`
	Low         int                 `json:"low"`
	VulnClasses []string            `json:"vulnclasses"`
	Tasks       []FindingTaskOption `json:"tasks"` // 有漏洞的任务(供「按任务」下拉)
}

type FindingTaskOption struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"` // 可选任务名称;空=未命名
	Description string `json:"description"`
	Count       int    `json:"count"`
}

type FindingAssetNode struct {
	Key       string `json:"key"`
	Parent    string `json:"parent,omitempty"`
	Kind      string `json:"kind"` // company|root_domain|subdomain|ip|service|app|endpoint|none
	Label     string `json:"label"`
	AssetID   int64  `json:"asset_id,omitempty"`
	CompanyID int64  `json:"company_id,omitempty"`
	// Self 是直接挂在该资产上的发现数;Total 含全部子孙且按 finding 去重
	// (一个发现挂多个资产时,只在共同祖先上计一次)。
	Self        int       `json:"self"`
	Total       int       `json:"total"`
	Critical    int       `json:"critical"`
	High        int       `json:"high"`
	Medium      int       `json:"medium"`
	Low         int       `json:"low"`
	LastFoundAt time.Time `json:"last_found_at"`
}

type FindingAssetTree struct {
	Nodes        []FindingAssetNode `json:"nodes"`
	FindingTotal int                `json:"finding_total"`
	// Truncated=true 表示为控制体积丢弃了 DroppedKinds 里的层级。
	Truncated    bool     `json:"truncated"`
	DroppedKinds []string `json:"dropped_kinds,omitempty"`
}

type FindingRetest struct {
	ID             int64           `json:"id"`
	FindingID      int64           `json:"finding_id"`
	ConversationID *int64          `json:"conversation_id"`
	Status         string          `json:"status"`
	Verdict        string          `json:"verdict"`
	Notes          string          `json:"notes"`
	Snapshot       json.RawMessage `json:"snapshot,omitempty"`
	Summary        string          `json:"summary"`
	Evidence       string          `json:"evidence"`
	Error          string          `json:"error"`
	CreatedAt      time.Time       `json:"created_at"`
	StartedAt      *time.Time      `json:"started_at"`
	FinishedAt     *time.Time      `json:"finished_at"`
}

type ActiveFindingRetest struct {
	ID             int64  `json:"id"`
	FindingID      int64  `json:"finding_id,string"`
	ConversationID int64  `json:"conversation_id"`
	Status         string `json:"status"`
}

type FindingFilter struct{ Severity, Status, VulnClass, TaskID, Query, Sort, AssetScope string }
type FindingQuery struct {
	Task        string
	Filter      FindingFilter
	Page, Limit int
	Paged       bool
}
type FindingPage struct {
	Items    []Finding `json:"items"`
	Total    int       `json:"total"`
	Page     int       `json:"page"`
	PageSize int       `json:"page_size"`
	Paged    bool      `json:"-"`
}
type FindingGroupPage struct {
	Items        []FindingGroup `json:"items"`
	Total        int            `json:"total"`
	FindingTotal int            `json:"finding_total"`
	Page         int            `json:"page"`
	PageSize     int            `json:"page_size"`
}
type FindingPatch struct{ Status, Severity, Name, VulnClass *string }

// FindingDeepen asks the finding's origin task for a high-priority human intent.
type FindingDeepen struct {
	FindingID   int64
	Description string
}

// FindingDeepenResult reports the persisted intent state observed at response
// time; a queued task keeps its intent open until a concurrency slot arrives.
type FindingDeepenResult struct {
	TaskID   string `json:"task_id"`
	IntentID string `json:"intent_id"`
	State    string `json:"state"`
	Queued   bool   `json:"queued"`
}

// FindingRetestStart starts a retest conversation, or joins the active one.
type FindingRetestStart struct {
	FindingID int64
	Notes     string
}

type FindingRetestStartResult struct {
	Retest  FindingRetest `json:"retest"`
	Created bool          `json:"created"`
}
type FindingExportQuery struct {
	Scope, Format string
	IDs           []int64
	Filter        FindingFilter
}

// FindingDownload identifies a runtime-owned file; no file handles cross layers.
type FindingDownload struct {
	ID                    uint64
	Filename, ContentType string
	Modified              time.Time
	Size                  int64
	Range                 bool
}
type FindingTrafficEdit struct {
	FindingID, BindingID, Version int64
	Role, Note                    *string
	Delete                        bool
	Order                         []int64
}
type FindingEvidencePreview struct {
	Content    string `json:"content"`
	Offset     int64  `json:"offset"`
	Total      int64  `json:"total"`
	NextOffset int64  `json:"next_offset"`
	Truncated  bool   `json:"truncated"`
	Binary     bool   `json:"binary"`
}
type FindingTrafficDetail struct {
	Binding  FindingTrafficBinding  `json:"binding"`
	Request  FindingEvidencePreview `json:"request"`
	Response FindingEvidencePreview `json:"response"`
}

// RecordFindingInput is the shared value input for recording a finding and its evidence.
type RecordFindingInput struct {
	TaskID, ExplorationID, IntentID                      int64
	VulnClass, Name, Severity, Summary, Evidence, Worker string
	AssetIDs                                             []int64
}
type RecordedFinding struct {
	FindingID int64           `json:"finding_id,string"`
	NodeID    int64           `json:"finding_node_id,string"`
	Traffic   *FindingTraffic `json:"traffic"`
}
