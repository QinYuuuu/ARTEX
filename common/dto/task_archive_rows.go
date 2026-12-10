package dto

import (
	"encoding/json"
	"time"
)

// Archive row types mirror persisted columns, including NULL values.
// Dynamic JSON columns remain raw; table rows themselves have concrete types.

type TaskArchiveTask struct {
	ID                   int64      `json:"id" bun:"id"`
	Name                 string     `json:"name" bun:"name"`
	CategoryID           *int64     `json:"category_id" bun:"category_id"`
	Description          string     `json:"description" bun:"description"`
	Goal                 string     `json:"goal" bun:"goal"`
	ExplorationID        int64      `json:"exploration_id" bun:"exploration_id"`
	Status               string     `json:"status" bun:"status"`
	Paused               bool       `json:"paused" bun:"paused"`
	Queued               bool       `json:"queued" bun:"queued"`
	QueuedAt             *time.Time `json:"queued_at" bun:"queued_at"`
	QueueMode            string     `json:"queue_mode" bun:"queue_mode"`
	LLMProfileID         *int64     `json:"llm_profile_id" bun:"llm_profile_id"`
	ActiveLLMProfileID   *int64     `json:"active_llm_profile_id" bun:"active_llm_profile_id"`
	LLMChainRevision     int64      `json:"llm_chain_revision" bun:"llm_chain_revision"`
	CompanyID            *int64     `json:"company_id" bun:"company_id"`
	ParentRef            *string    `json:"parent_ref" bun:"parent_ref"`
	TimeoutSeconds       int        `json:"timeout_seconds" bun:"timeout_seconds"`
	PlanHeartbeatSeconds int        `json:"plan_heartbeat_seconds" bun:"plan_heartbeat_seconds"`
	CoverageEnabled      bool       `json:"coverage_enabled" bun:"coverage_enabled"`
	PinnedAt             *time.Time `json:"pinned_at" bun:"pinned_at"`
	FirstRunAt           *time.Time `json:"first_run_at" bun:"first_run_at"`
	DeadlineAt           *time.Time `json:"deadline_at" bun:"deadline_at"`
	ArchivedAt           *time.Time `json:"archived_at" bun:"archived_at"`
	DeletedAt            *time.Time `json:"deleted_at" bun:"deleted_at"`
	CompletedAt          *time.Time `json:"completed_at" bun:"completed_at"`
	CreatedAt            time.Time  `json:"created_at" bun:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at" bun:"updated_at"`
}

type TaskArchiveExploration struct {
	ID          int64     `json:"id" bun:"id"`
	Description *string   `json:"description" bun:"description"`
	Goal        string    `json:"goal" bun:"goal"`
	Status      string    `json:"status" bun:"status"`
	CreatedAt   time.Time `json:"created_at" bun:"created_at"`
	UpdatedAt   time.Time `json:"updated_at" bun:"updated_at"`
	RoundNo     int64     `json:"round_no" bun:"round_no"`
}

type TaskArchiveExplorationNode struct {
	ID             int64           `json:"id" bun:"id"`
	ExplorationID  int64           `json:"exploration_id" bun:"exploration_id"`
	Kind           string          `json:"kind" bun:"kind"`
	Payload        json.RawMessage `json:"payload" bun:"payload"`
	Priority       int             `json:"priority" bun:"priority"`
	State          string          `json:"state" bun:"state"`
	Origin         *string         `json:"origin" bun:"origin"`
	Owner          *string         `json:"owner" bun:"owner"`
	BlockedReason  *string         `json:"blocked_reason" bun:"blocked_reason"`
	DeleteReason   *string         `json:"delete_reason" bun:"delete_reason"`
	CreatedAt      time.Time       `json:"created_at" bun:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at" bun:"updated_at"`
	CompletedAt    *time.Time      `json:"completed_at" bun:"completed_at"`
	ContentVersion int             `json:"content_version" bun:"content_version"`
	ColdSinceRound *int64          `json:"cold_since_round" bun:"cold_since_round"`
}

type TaskArchiveExplorationEdge struct {
	ExplorationID int64     `json:"exploration_id" bun:"exploration_id"`
	SrcID         int64     `json:"src_id" bun:"src_id"`
	DstID         int64     `json:"dst_id" bun:"dst_id"`
	Rel           string    `json:"rel" bun:"rel"`
	CreatedAt     time.Time `json:"created_at" bun:"created_at"`
}

type TaskArchiveExplorationAnchor struct {
	NodeID  int64 `json:"node_id" bun:"node_id"`
	AssetID int64 `json:"asset_id" bun:"asset_id"`
}

type TaskArchiveTaskConstraint struct {
	ID            int64     `json:"id" bun:"id"`
	ExplorationID int64     `json:"exploration_id" bun:"exploration_id"`
	Kind          string    `json:"kind" bun:"kind"`
	Text          string    `json:"text" bun:"text"`
	Origin        *string   `json:"origin" bun:"origin"`
	CreatedAt     time.Time `json:"created_at" bun:"created_at"`
	UpdatedAt     time.Time `json:"updated_at" bun:"updated_at"`
}

type TaskArchiveActivity struct {
	ID               int64           `json:"id" bun:"id"`
	ExplorationID    int64           `json:"exploration_id" bun:"exploration_id"`
	NodeID           *int64          `json:"node_id" bun:"node_id"`
	Worker           *string         `json:"worker" bun:"worker"`
	Kind             *string         `json:"kind" bun:"kind"`
	Tool             *string         `json:"tool" bun:"tool"`
	ToolUseID        *string         `json:"tool_use_id" bun:"tool_use_id"`
	IsError          bool            `json:"is_error" bun:"is_error"`
	Summary          *string         `json:"summary" bun:"summary"`
	Detail           *string         `json:"detail" bun:"detail"`
	Metadata         json.RawMessage `json:"metadata" bun:"metadata"`
	InputTokens      *int            `json:"input_tokens" bun:"input_tokens"`
	OutputTokens     *int            `json:"output_tokens" bun:"output_tokens"`
	CacheReadTokens  *int            `json:"cache_read_tokens" bun:"cache_read_tokens"`
	CacheWriteTokens *int            `json:"cache_write_tokens" bun:"cache_write_tokens"`
	CreatedAt        time.Time       `json:"created_at" bun:"created_at"`
	MainSeg          *int            `json:"main_seg" bun:"main_seg"`
}

type TaskArchiveTaskRelation struct {
	TaskID       int64     `json:"task_id" bun:"task_id"`
	SourceTaskID int64     `json:"source_task_id" bun:"source_task_id"`
	CreatedAt    time.Time `json:"created_at" bun:"created_at"`
}

type TaskArchiveTaskAssetLink struct {
	TaskID        int64     `json:"task_id" bun:"task_id"`
	AssetID       int64     `json:"asset_id" bun:"asset_id"`
	Source        string    `json:"source" bun:"source"`
	SourceSummary string    `json:"source_summary" bun:"source_summary"`
	SourceNodeID  *int64    `json:"source_node_id" bun:"source_node_id"`
	CreatedAt     time.Time `json:"created_at" bun:"created_at"`
	UpdatedAt     time.Time `json:"updated_at" bun:"updated_at"`
}

type TaskArchiveTaskLLMProfile struct {
	TaskID      int64      `json:"task_id" bun:"task_id"`
	ProfileID   int64      `json:"profile_id" bun:"profile_id"`
	Position    int        `json:"position" bun:"position"`
	Status      string     `json:"status" bun:"status"`
	LastError   *string    `json:"last_error" bun:"last_error"`
	ExhaustedAt *time.Time `json:"exhausted_at" bun:"exhausted_at"`
	CreatedAt   time.Time  `json:"created_at" bun:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at" bun:"updated_at"`
}

type TaskArchiveTaskScope struct {
	ID        int64     `json:"id" bun:"id"`
	TaskID    int64     `json:"task_id" bun:"task_id"`
	Kind      string    `json:"kind" bun:"kind"`
	CompanyID *int64    `json:"company_id" bun:"company_id"`
	Domain    *string   `json:"domain" bun:"domain"`
	Net       *string   `json:"net" bun:"net"`
	Value     *string   `json:"value" bun:"value"`
	Source    string    `json:"source" bun:"source"`
	Reason    *string   `json:"reason" bun:"reason"`
	CreatedAt time.Time `json:"created_at" bun:"created_at"`
}

type TaskArchiveFinding struct {
	ID                    int64     `json:"id" bun:"id"`
	TaskID                *int64    `json:"task_id" bun:"task_id"`
	NodeID                *int64    `json:"node_id" bun:"node_id"`
	Vulnclass             string    `json:"vulnclass" bun:"vulnclass"`
	Name                  string    `json:"name" bun:"name"`
	Severity              string    `json:"severity" bun:"severity"`
	Summary               string    `json:"summary" bun:"summary"`
	Evidence              string    `json:"evidence" bun:"evidence"`
	Worker                string    `json:"worker" bun:"worker"`
	AssetIDs              []int64   `json:"asset_ids" bun:"asset_ids"`
	Status                string    `json:"status" bun:"status"`
	Report                string    `json:"report" bun:"report"`
	CreatedAt             time.Time `json:"created_at" bun:"created_at"`
	EvidenceVersion       int64     `json:"evidence_version" bun:"evidence_version"`
	ReportEvidenceVersion int64     `json:"report_evidence_version" bun:"report_evidence_version"`
}

type TaskArchiveFindingTrafficBinding struct {
	ID         int64     `json:"id" bun:"id"`
	FindingID  int64     `json:"finding_id" bun:"finding_id"`
	SnapshotID string    `json:"snapshot_id" bun:"snapshot_id"`
	Role       string    `json:"role" bun:"role"`
	Note       string    `json:"note" bun:"note"`
	Position   int       `json:"position" bun:"position"`
	CreatedAt  time.Time `json:"created_at" bun:"created_at"`
}

type TaskArchiveTrafficEvidenceSnapshot struct {
	ID              string     `json:"id" bun:"id"`
	SourceTrafficID string     `json:"source_traffic_id" bun:"source_traffic_id"`
	CapturedAt      int64      `json:"captured_at" bun:"captured_at"`
	URL             string     `json:"url" bun:"url"`
	Method          string     `json:"method" bun:"method"`
	Status          int        `json:"status" bun:"status"`
	ContentType     string     `json:"content_type" bun:"content_type"`
	ReqHead         string     `json:"req_head" bun:"req_head"`
	RespHead        string     `json:"resp_head" bun:"resp_head"`
	ReqHash         string     `json:"req_hash" bun:"req_hash"`
	RespHash        string     `json:"resp_hash" bun:"resp_hash"`
	ReqLen          int64      `json:"req_len" bun:"req_len"`
	RespLen         int64      `json:"resp_len" bun:"resp_len"`
	UnreferencedAt  *time.Time `json:"unreferenced_at" bun:"unreferenced_at"`
	CreatedAt       time.Time  `json:"created_at" bun:"created_at"`
}

type TaskArchiveLLMRecord struct {
	ID           int64      `json:"id" bun:"id"`
	Ts           *time.Time `json:"ts" bun:"ts"`
	Model        *string    `json:"model" bun:"model"`
	ProfileName  *string    `json:"profile_name" bun:"profile_name"`
	SessionID    *string    `json:"session_id" bun:"session_id"`
	TaskID       *string    `json:"task_id" bun:"task_id"`
	Worker       *string    `json:"worker" bun:"worker"`
	LatencyMs    *int       `json:"latency_ms" bun:"latency_ms"`
	InputTokens  *int       `json:"input_tokens" bun:"input_tokens"`
	OutputTokens *int       `json:"output_tokens" bun:"output_tokens"`
	CacheRead    *int       `json:"cache_read" bun:"cache_read"`
	CacheWrite   *int       `json:"cache_write" bun:"cache_write"`
	Status       *string    `json:"status" bun:"status"`
	Error        *string    `json:"error" bun:"error"`
	RequestBody  *string    `json:"request_body" bun:"request_body"`
	ResponseBody *string    `json:"response_body" bun:"response_body"`
	RawRequest   *string    `json:"raw_request" bun:"raw_request"`
	RawResponse  *string    `json:"raw_response" bun:"raw_response"`
}

type TaskArchiveLLMUsage struct {
	ID            int64     `json:"id" bun:"id"`
	Ts            time.Time `json:"ts" bun:"ts"`
	TaskID        *string   `json:"task_id" bun:"task_id"`
	ExplorationID *int64    `json:"exploration_id" bun:"exploration_id"`
	Worker        *string   `json:"worker" bun:"worker"`
	Model         *string   `json:"model" bun:"model"`
	ProfileName   *string   `json:"profile_name" bun:"profile_name"`
	LatencyMs     *int      `json:"latency_ms" bun:"latency_ms"`
	InputTokens   int       `json:"input_tokens" bun:"input_tokens"`
	OutputTokens  int       `json:"output_tokens" bun:"output_tokens"`
	CacheRead     int       `json:"cache_read" bun:"cache_read"`
	CacheWrite    int       `json:"cache_write" bun:"cache_write"`
	Status        *string   `json:"status" bun:"status"`
}

type TaskArchiveSkillUsage struct {
	ID            int64     `json:"id" bun:"id"`
	Ts            time.Time `json:"ts" bun:"ts"`
	Skill         string    `json:"skill" bun:"skill"`
	AgentKey      *string   `json:"agent_key" bun:"agent_key"`
	TaskID        *int64    `json:"task_id" bun:"task_id"`
	ExplorationID *int64    `json:"exploration_id" bun:"exploration_id"`
	IntentID      *int64    `json:"intent_id" bun:"intent_id"`
	SessionID     *string   `json:"session_id" bun:"session_id"`
	ArgsLen       int       `json:"args_len" bun:"args_len"`
	Found         bool      `json:"found" bun:"found"`
}

type TaskArchiveToolUsage struct {
	ID            int64     `json:"id" bun:"id"`
	Ts            time.Time `json:"ts" bun:"ts"`
	ToolKey       string    `json:"tool_key" bun:"tool_key"`
	AgentKey      *string   `json:"agent_key" bun:"agent_key"`
	TaskID        *int64    `json:"task_id" bun:"task_id"`
	ExplorationID *int64    `json:"exploration_id" bun:"exploration_id"`
	IntentID      *int64    `json:"intent_id" bun:"intent_id"`
	SessionID     *string   `json:"session_id" bun:"session_id"`
}

type TaskArchiveInterceptPending struct {
	ID             int64           `json:"id" bun:"id"`
	RuleID         *int64          `json:"rule_id" bun:"rule_id"`
	ConversationID *int64          `json:"conversation_id" bun:"conversation_id"`
	TaskID         *string         `json:"task_id" bun:"task_id"`
	AgentName      string          `json:"agent_name" bun:"agent_name"`
	ToolName       string          `json:"tool_name" bun:"tool_name"`
	ToolInput      json.RawMessage `json:"tool_input" bun:"tool_input"`
	Status         string          `json:"status" bun:"status"`
	Reason         string          `json:"reason" bun:"reason"`
	DecidedAt      *time.Time      `json:"decided_at" bun:"decided_at"`
	CreatedAt      time.Time       `json:"created_at" bun:"created_at"`
	Audit          json.RawMessage `json:"audit" bun:"audit"`
	DecisionSource string          `json:"decision_source" bun:"decision_source"`
}

type TaskArchiveSideQuestionSession struct {
	SessionKey     string          `json:"session_key" bun:"session_key"`
	ConversationID *int64          `json:"conversation_id" bun:"conversation_id"`
	TaskID         *int64          `json:"task_id" bun:"task_id"`
	ExplorationID  *int64          `json:"exploration_id" bun:"exploration_id"`
	IntentID       *int64          `json:"intent_id" bun:"intent_id"`
	RunID          int64           `json:"run_id" bun:"run_id"`
	Version        int64           `json:"version" bun:"version"`
	Snapshot       json.RawMessage `json:"snapshot" bun:"snapshot"`
	Generation     int64           `json:"generation" bun:"generation"`
	Memory         json.RawMessage `json:"memory" bun:"memory"`
}

type TaskArchiveSideQuestionRequest struct {
	ID          string          `json:"id" bun:"id"`
	Ordinal     int64           `json:"ordinal" bun:"ordinal"`
	SessionKey  string          `json:"session_key" bun:"session_key"`
	Generation  int64           `json:"generation" bun:"generation"`
	ClientID    string          `json:"client_id" bun:"client_id"`
	Question    string          `json:"question" bun:"question"`
	Answer      string          `json:"answer" bun:"answer"`
	Status      string          `json:"status" bun:"status"`
	Error       string          `json:"error" bun:"error"`
	Model       json.RawMessage `json:"model" bun:"model"`
	SnapshotAt  time.Time       `json:"snapshot_at" bun:"snapshot_at"`
	CreatedAt   time.Time       `json:"created_at" bun:"created_at"`
	Sequence    int64           `json:"sequence" bun:"sequence"`
	Usage       json.RawMessage `json:"usage" bun:"usage"`
	ContextInfo json.RawMessage `json:"context_info" bun:"context_info"`
}

type TaskArchiveAsset struct {
	ID             int64             `json:"id" bun:"id"`
	Type           string            `json:"type" bun:"type"`
	CompanyID      *int64            `json:"company_id" bun:"company_id"`
	CompanySource  string            `json:"company_source" bun:"company_source"`
	TaskIDs        []int64           `json:"task_ids" bun:"task_ids,array"`
	Domain         *string           `json:"domain" bun:"domain"`
	RootDomain     *string           `json:"root_domain" bun:"root_domain"`
	IP             *string           `json:"ip" bun:"ip"`
	CSegment       *string           `json:"c_segment" bun:"c_segment"`
	Port           *int              `json:"port" bun:"port"`
	ICP            *string           `json:"icp" bun:"icp"`
	BoundDomains   []string          `json:"bound_domains" bun:"bound_domains,array"`
	OpenPorts      []json.RawMessage `json:"open_ports" bun:"open_ports,array"`
	RecordType     *string           `json:"record_type" bun:"record_type"`
	RecordValue    []string          `json:"record_value" bun:"record_value,array"`
	BundleID       *string           `json:"bundle_id" bun:"bundle_id"`
	AppName        *string           `json:"app_name" bun:"app_name"`
	Category       *string           `json:"category" bun:"category"`
	AppDescription *string           `json:"app_description" bun:"app_description"`
	AppICP         *string           `json:"app_icp" bun:"app_icp"`
	URL            *string           `json:"url" bun:"url"`
	ServiceType    *string           `json:"service_type" bun:"service_type"`
	ServiceName    *string           `json:"service_name" bun:"service_name"`
	FaviconMMH3    *string           `json:"favicon_mmh3" bun:"favicon_mmh3"`
	StatusCode     *int              `json:"status_code" bun:"status_code"`
	ContentLength  *int64            `json:"content_length" bun:"content_length"`
	PageTitle      *string           `json:"page_title" bun:"page_title"`
	Technologies   []string          `json:"technologies" bun:"technologies,array"`
	Auth           []json.RawMessage `json:"auth" bun:"auth,array"`
	Method         *string           `json:"method" bun:"method"`
	Params         []json.RawMessage `json:"params" bun:"params,array"`
	Extra          json.RawMessage   `json:"extra" bun:"extra"`
	CreatedAt      time.Time         `json:"created_at" bun:"created_at"`
	LastSeen       time.Time         `json:"last_seen" bun:"last_seen"`
	UpdatedAt      time.Time         `json:"updated_at" bun:"updated_at"`
}
