package dto

// CoverageByType is one asset-type row of a task coverage summary.
type CoverageByType struct {
	Type   string `json:"type"`
	Total  int    `json:"total"`
	Tested int    `json:"tested"`
}

// TaskCoverage mirrors the legacy coverage payload, including pct=null when the
// denominator is zero.
type TaskCoverage struct {
	Enabled     bool             `json:"enabled"`
	ScopeRows   int              `json:"scope_rows"`
	Denominator int              `json:"denominator"`
	Tested      int              `json:"tested"`
	Pct         *float64         `json:"pct"`
	ByType      []CoverageByType `json:"by_type"`
}

// TaskCoverageGraphNode is one asset-coverage graph node.
type TaskCoverageGraphNode struct {
	Key         string `json:"key"`
	Kind        string `json:"kind"`
	Label       string `json:"label"`
	Tested      bool   `json:"tested"`
	InScope     bool   `json:"in_scope"`
	AssetID     int64  `json:"asset_id,omitempty"`
	CompanyID   int64  `json:"company_id,omitempty"`
	Domain      string `json:"domain,omitempty"`
	RootDomain  string `json:"root_domain,omitempty"`
	IP          string `json:"ip,omitempty"`
	URL         string `json:"url,omitempty"`
	Port        int    `json:"port,omitempty"`
	ServiceType string `json:"service_type,omitempty"`
	AppName     string `json:"app_name,omitempty"`
	PageTitle   string `json:"page_title,omitempty"`
	StatusCode  int    `json:"status_code,omitempty"`
}

type TaskCoverageGraphEdge struct {
	Src string `json:"src"`
	Dst string `json:"dst"`
}

type TaskCoverageGraph struct {
	Nodes []TaskCoverageGraphNode `json:"nodes"`
	Edges []TaskCoverageGraphEdge `json:"edges"`
}

// TaskAssetRef is one intent/fact/finding anchored to an asset.
type TaskAssetRef struct {
	ID           int64  `json:"id"`
	Kind         string `json:"kind"`
	State        string `json:"state"`
	Summary      string `json:"summary"`
	SourceTaskID string `json:"source_task_id,omitempty"`
	Inherited    bool   `json:"inherited,omitempty"`
}

type TaskAssetRefs struct {
	Intents  []TaskAssetRef `json:"intents"`
	Facts    []TaskAssetRef `json:"facts"`
	Findings []TaskAssetRef `json:"findings"`
}

// TaskAssetAttachInput keeps the explicit-null vs empty-list distinction for
// scope through CompanyScopeInputs.
type TaskAssetAttachInput struct {
	AssetIDs      []int64            `json:"asset_ids"`
	SourceSummary string             `json:"source_summary"`
	Scope         CompanyScopeInputs `json:"scope"`
}

// TaskAssetMutation summarizes an asset_ids attach request.
type TaskAssetMutation struct {
	Requested int `json:"requested"`
	Attached  int `json:"attached"`
	Existing  int `json:"existing"`
}

// TaskAssetScopeMutation summarizes a free-form scope registration.
type TaskAssetScopeMutation struct {
	Requested      int `json:"requested"`
	AssetsLinked   int `json:"assets_linked"`
	AssetsExisting int `json:"assets_existing"`
	ScopesAdded    int `json:"scopes_added"`
	ScopesExisting int `json:"scopes_existing"`
}

// TaskAssetAttachResult carries whichever mutation the attach branch produced.
type TaskAssetAttachResult struct {
	Mutation *TaskAssetMutation
	Scope    *TaskAssetScopeMutation
}

// IntentAsset is an asset explicitly anchored to a worker intent.
type IntentAsset struct {
	IntentID      int64  `json:"intent_id"`
	AssetID       int64  `json:"asset_id"`
	Type          string `json:"type"`
	Label         string `json:"label"`
	Source        string `json:"source"`
	SourceSummary string `json:"source_summary"`
	SourceNodeID  *int64 `json:"source_node_id,omitempty"`
	SourceTaskID  int64  `json:"source_task_id"`
	Inherited     bool   `json:"inherited"`
}

// TaskScope is one task_scope row (coverage denominator source).
type TaskScope struct {
	ID          int64  `json:"id"`
	TaskID      int64  `json:"task_id"`
	Kind        string `json:"kind"`
	CompanyID   *int64 `json:"company_id,omitempty"`
	CompanyName string `json:"company_name,omitempty"`
	Domain      string `json:"domain,omitempty"`
	Net         string `json:"net,omitempty"`
	Value       string `json:"value,omitempty"`
	Source      string `json:"source"`
	Reason      string `json:"reason,omitempty"`
}

type TaskScopeAddInput struct {
	Kind   string `json:"kind"`
	Value  string `json:"value"`
	Reason string `json:"reason"`
}

// Goal is the goal-management card shape; the payload is unpacked into
// text/vulnclass.
type Goal struct {
	ID        string `json:"id"`
	Text      string `json:"text"`
	VulnClass string `json:"vulnclass,omitempty"`
	State     string `json:"state"`
	Origin    string `json:"origin,omitempty"`
	TS        string `json:"ts"`
}

type GoalList struct {
	Goals []Goal `json:"goals"`
}

type GoalInput struct {
	Text      string `json:"text"`
	VulnClass string `json:"vulnclass"`
}

// Constraint is one operation constraint (allow/deny).
type Constraint struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Text   string `json:"text"`
	Origin string `json:"origin,omitempty"`
	TS     string `json:"ts,omitempty"`
}

type ConstraintList struct {
	Constraints []Constraint `json:"constraints"`
}

type ConstraintInput struct {
	Text string `json:"text"`
	Kind string `json:"kind"`
}

// TaskLLMPatch replaces a task's ordered provider chain.
type TaskLLMPatch struct {
	LLMProfileIDs      []int64 `json:"llm_profile_ids"`
	ActiveLLMProfileID *int64  `json:"active_llm_profile_id"`
}

type TaskLLMUpdateResult struct {
	ID                 string    `json:"id"`
	LLMProfileIDs      []int64   `json:"llm_profile_ids"`
	ActiveLLMProfileID *int64    `json:"active_llm_profile_id"`
	LLMFailoverState   string    `json:"llm_failover_state"`
	ReopenedIntents    int64     `json:"reopened_intents"`
	SwitchEvent        *Activity `json:"switch_event,omitempty"`
}

// TaskLLMResolution is one role's resolved provider.
type TaskLLMResolution struct {
	ProfileID *int64 `json:"profile_id,omitempty"`
	Name      string `json:"name"`
	Format    string `json:"format"`
	Model     string `json:"model"`
	Source    string `json:"source"`
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

type TaskLLMRoles struct {
	MainAgent TaskLLMResolution `json:"mainagent"`
	Planner   TaskLLMResolution `json:"planner"`
	Worker    TaskLLMResolution `json:"worker"`
}

// TaskWorkContext is the runtime-owned task identity and feature flags needed
// by task-scoped asset queries.
type TaskWorkContext struct {
	ID              int64
	ExplorationID   int64
	CoverageEnabled bool
	AssetsReady     bool
}
