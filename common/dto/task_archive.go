package dto

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

var ErrTaskArchiveFormatMismatch = errors.New("task archive format is not supported")

const (
	TaskArchiveFormatVersion       = 3
	TaskArchiveLegacyFormatVersion = 1
	TaskArchiveLLMRecordsPath      = "database/llm_records.ndjson"
)

func IsTaskArchiveFormatSupported(version int) bool {
	return version >= TaskArchiveLegacyFormatVersion && version <= TaskArchiveFormatVersion
}

// TaskArchiveSnapshot is serialized into manifest.json inside the cold package.
// Small tables remain JSON arrays in Tables. Large v2 tables are streamed to
// package files listed in StreamedTables so their size is not bounded by memory.
type TaskArchiveSnapshot struct {
	FormatVersion     int                       `json:"format_version"`
	CreatedAt         time.Time                 `json:"created_at"`
	TaskID            int64                     `json:"task_id"`
	ExplorationID     int64                     `json:"exploration_id"`
	SourceTaskIDs     []int64                   `json:"source_task_ids"`
	Hosts             []string                  `json:"hosts"`
	ExclusiveHosts    []string                  `json:"exclusive_hosts"`
	ExclusiveAssetIDs []int64                   `json:"exclusive_asset_ids"`
	Tables            TaskArchiveTables         `json:"tables"`
	StreamedTables    TaskArchiveStreamedTables `json:"streamed_tables,omitzero"`
	DataCounts        TaskArchiveDataCounts     `json:"data_counts"`
	AggregateStats    TaskArchiveAggregateStats `json:"aggregate_stats"`
}

// ValidateFormat checks the manifest version and supported external table layout.
func (s *TaskArchiveSnapshot) ValidateFormat() error {
	if s == nil || !IsTaskArchiveFormatSupported(s.FormatVersion) {
		return ErrTaskArchiveFormatMismatch
	}
	if path := s.StreamedTables.LLMRecords; path != nil && (s.FormatVersion < 2 || *path != TaskArchiveLLMRecordsPath) {
		return fmt.Errorf("%w: unsupported streamed table metadata", ErrTaskArchiveFormatMismatch)
	}
	return nil
}

// TaskArchiveTables contains typed database rows for restoration.
type TaskArchiveTables struct {
	Tasks                    []TaskArchiveTask                    `json:"tasks,omitzero"`
	Explorations             []TaskArchiveExploration             `json:"explorations,omitzero"`
	ExplorationNodes         []TaskArchiveExplorationNode         `json:"exploration_nodes,omitzero"`
	ExplorationEdges         []TaskArchiveExplorationEdge         `json:"exploration_edges,omitzero"`
	ExplorationAnchors       []TaskArchiveExplorationAnchor       `json:"exploration_anchors,omitzero"`
	TaskConstraints          []TaskArchiveTaskConstraint          `json:"task_constraints,omitzero"`
	Activity                 []TaskArchiveActivity                `json:"activity,omitzero"`
	TaskRelations            []TaskArchiveTaskRelation            `json:"task_relations,omitzero"`
	TaskAssetLinks           []TaskArchiveTaskAssetLink           `json:"task_asset_links,omitzero"`
	TaskLLMProfiles          []TaskArchiveTaskLLMProfile          `json:"task_llm_profiles,omitzero"`
	TaskScope                []TaskArchiveTaskScope               `json:"task_scope,omitzero"`
	Findings                 []TaskArchiveFinding                 `json:"findings,omitzero"`
	FindingTrafficBindings   []TaskArchiveFindingTrafficBinding   `json:"finding_traffic_bindings,omitzero"`
	TrafficEvidenceSnapshots []TaskArchiveTrafficEvidenceSnapshot `json:"traffic_evidence_snapshots,omitzero"`
	LLMRecords               []TaskArchiveLLMRecord               `json:"llm_records,omitzero"`
	LLMUsage                 []TaskArchiveLLMUsage                `json:"llm_usage,omitzero"`
	SkillUsage               []TaskArchiveSkillUsage              `json:"skill_usage,omitzero"`
	ToolUsage                []TaskArchiveToolUsage               `json:"tool_usage,omitzero"`
	InterceptPending         []TaskArchiveInterceptPending        `json:"intercept_pending,omitzero"`
	SideQuestionSessions     []TaskArchiveSideQuestionSession     `json:"side_question_sessions,omitzero"`
	SideQuestionRequests     []TaskArchiveSideQuestionRequest     `json:"side_question_requests,omitzero"`
	Assets                   []TaskArchiveAsset                   `json:"assets,omitzero"`
}

type TaskArchiveDataCounts struct {
	Tasks                    int64 `json:"tasks"`
	Explorations             int64 `json:"explorations"`
	ExplorationNodes         int64 `json:"exploration_nodes"`
	ExplorationEdges         int64 `json:"exploration_edges"`
	ExplorationAnchors       int64 `json:"exploration_anchors"`
	TaskConstraints          int64 `json:"task_constraints"`
	Activity                 int64 `json:"activity"`
	TaskRelations            int64 `json:"task_relations"`
	TaskAssetLinks           int64 `json:"task_asset_links"`
	TaskLLMProfiles          int64 `json:"task_llm_profiles"`
	TaskScope                int64 `json:"task_scope"`
	Findings                 int64 `json:"findings"`
	FindingTrafficBindings   int64 `json:"finding_traffic_bindings"`
	TrafficEvidenceSnapshots int64 `json:"traffic_evidence_snapshots"`
	LLMRecords               int64 `json:"llm_records"`
	LLMUsage                 int64 `json:"llm_usage"`
	SkillUsage               int64 `json:"skill_usage"`
	ToolUsage                int64 `json:"tool_usage"`
	InterceptPending         int64 `json:"intercept_pending"`
	SideQuestionSessions     int64 `json:"side_question_sessions"`
	SideQuestionRequests     int64 `json:"side_question_requests"`
	Assets                   int64 `json:"assets"`
	Traffic                  int64 `json:"traffic,omitempty"`
}

type TaskArchiveStreamedTables struct {
	LLMRecords *string `json:"llm_records,omitempty"`
}

// Reject unknown stream files rather than silently discarding unsupported metadata.
func (s *TaskArchiveStreamedTables) UnmarshalJSON(raw []byte) error {
	var decoded struct {
		LLMRecords json.RawMessage `json:"llm_records"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&decoded); err != nil {
		return fmt.Errorf("%w: %v", ErrTaskArchiveFormatMismatch, err)
	}
	s.LLMRecords = nil
	if len(decoded.LLMRecords) > 0 {
		var path string
		if err := json.Unmarshal(decoded.LLMRecords, &path); err != nil {
			return fmt.Errorf("%w: %v", ErrTaskArchiveFormatMismatch, err)
		}
		s.LLMRecords = &path
	}
	return nil
}

// SetTable decodes rows at the database cursor boundary.
func (s *TaskArchiveSnapshot) SetTable(name string, rows json.RawMessage, count int64) error {
	switch name {
	case "tasks":
		return decodeArchiveTable(rows, &s.Tables.Tasks, &s.DataCounts.Tasks, count)
	case "explorations":
		return decodeArchiveTable(rows, &s.Tables.Explorations, &s.DataCounts.Explorations, count)
	case "exploration_nodes":
		return decodeArchiveTable(rows, &s.Tables.ExplorationNodes, &s.DataCounts.ExplorationNodes, count)
	case "exploration_edges":
		return decodeArchiveTable(rows, &s.Tables.ExplorationEdges, &s.DataCounts.ExplorationEdges, count)
	case "exploration_anchors":
		return decodeArchiveTable(rows, &s.Tables.ExplorationAnchors, &s.DataCounts.ExplorationAnchors, count)
	case "task_constraints":
		return decodeArchiveTable(rows, &s.Tables.TaskConstraints, &s.DataCounts.TaskConstraints, count)
	case "activity":
		return decodeArchiveTable(rows, &s.Tables.Activity, &s.DataCounts.Activity, count)
	case "task_relations":
		return decodeArchiveTable(rows, &s.Tables.TaskRelations, &s.DataCounts.TaskRelations, count)
	case "task_asset_links":
		return decodeArchiveTable(rows, &s.Tables.TaskAssetLinks, &s.DataCounts.TaskAssetLinks, count)
	case "task_llm_profiles":
		return decodeArchiveTable(rows, &s.Tables.TaskLLMProfiles, &s.DataCounts.TaskLLMProfiles, count)
	case "task_scope":
		return decodeArchiveTable(rows, &s.Tables.TaskScope, &s.DataCounts.TaskScope, count)
	case "findings":
		return decodeArchiveTable(rows, &s.Tables.Findings, &s.DataCounts.Findings, count)
	case "finding_traffic_bindings":
		return decodeArchiveTable(rows, &s.Tables.FindingTrafficBindings, &s.DataCounts.FindingTrafficBindings, count)
	case "traffic_evidence_snapshots":
		return decodeArchiveTable(rows, &s.Tables.TrafficEvidenceSnapshots, &s.DataCounts.TrafficEvidenceSnapshots, count)
	case "llm_records":
		return decodeArchiveTable(rows, &s.Tables.LLMRecords, &s.DataCounts.LLMRecords, count)
	case "llm_usage":
		return decodeArchiveTable(rows, &s.Tables.LLMUsage, &s.DataCounts.LLMUsage, count)
	case "skill_usage":
		return decodeArchiveTable(rows, &s.Tables.SkillUsage, &s.DataCounts.SkillUsage, count)
	case "tool_usage":
		return decodeArchiveTable(rows, &s.Tables.ToolUsage, &s.DataCounts.ToolUsage, count)
	case "intercept_pending":
		return decodeArchiveTable(rows, &s.Tables.InterceptPending, &s.DataCounts.InterceptPending, count)
	case "side_question_sessions":
		return decodeArchiveTable(rows, &s.Tables.SideQuestionSessions, &s.DataCounts.SideQuestionSessions, count)
	case "side_question_requests":
		return decodeArchiveTable(rows, &s.Tables.SideQuestionRequests, &s.DataCounts.SideQuestionRequests, count)
	case "assets":
		return decodeArchiveTable(rows, &s.Tables.Assets, &s.DataCounts.Assets, count)
	default:
		return fmt.Errorf("unsupported archive table %q", name)
	}
}

func decodeArchiveTable[T any](raw []byte, dest *[]T, count *int64, n int64) error {
	var rows []T
	if err := decodeArchiveJSON(raw, &rows); err != nil {
		return err
	}
	*dest, *count = rows, n
	return nil
}

// Refuse unknown columns rather than silently losing them on the next export.
func (t *TaskArchiveTables) UnmarshalJSON(raw []byte) error {
	type tables TaskArchiveTables
	var decoded tables
	if err := decodeArchiveJSON(raw, &decoded); err != nil {
		return err
	}
	*t = TaskArchiveTables(decoded)
	return nil
}

func decodeArchiveJSON(raw []byte, dest any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dest); err != nil {
		return fmt.Errorf("%w: %v", ErrTaskArchiveFormatMismatch, err)
	}
	return nil
}

type TaskArchiveAggregateStats struct {
	Tokens            TaskArchiveTokenTotals  `json:"tokens"`
	TokenProfiles     []ProfileUsage          `json:"token_profiles"`
	TokenDaily        []ProfileDayUsage       `json:"token_daily"`
	Skills            map[string]int          `json:"skills"`
	SkillStats        []SkillStat             `json:"skill_stats"`
	MissingSkillStats []SkillStat             `json:"missing_skill_stats"`
	Tools             map[string]int64        `json:"tools"`
	Findings          map[string]int64        `json:"findings"`
	FindingStats      TaskArchiveFindingStats `json:"finding_stats"`
}

type TaskArchiveTokenTotals struct {
	Calls            int64 `json:"calls"`
	InputTokens      int64 `json:"input_tokens"`
	OutputTokens     int64 `json:"output_tokens"`
	CacheReadTokens  int64 `json:"cache_read_tokens"`
	CacheWriteTokens int64 `json:"cache_write_tokens"`
}

type TaskArchiveFindingStats struct {
	Total       int      `json:"total"`
	Pending     int      `json:"pending"`
	Critical    int      `json:"critical"`
	High        int      `json:"high"`
	Medium      int      `json:"medium"`
	Low         int      `json:"low"`
	VulnClasses []string `json:"vulnclasses"`
}

type ProfileUsage struct {
	ProfileName      string `json:"profile_name"`
	Calls            int    `json:"calls"`
	Tasks            int    `json:"tasks"`
	InputTokens      int    `json:"input_tokens"`
	OutputTokens     int    `json:"output_tokens"`
	CacheReadTokens  int    `json:"cache_read_tokens"`
	CacheWriteTokens int    `json:"cache_write_tokens"`
}

type ProfileDayUsage struct {
	ProfileName     string `json:"profile_name"`
	Date            string `json:"date"` // YYYY-MM-DD (UTC)
	InputTokens     int    `json:"input_tokens"`
	OutputTokens    int    `json:"output_tokens"`
	CacheReadTokens int    `json:"cache_read_tokens"`
}

type SkillStat struct {
	Skill    string     `json:"skill"`
	Calls    int        `json:"calls"`
	Tasks    int        `json:"tasks"`     // distinct tasks that loaded it (chat runs excluded)
	Agents   []string   `json:"agents"`    // agent keys that loaded it, most-used first
	LastUsed *time.Time `json:"last_used"` // nil when never called
}
