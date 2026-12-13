package dto

import "time"

// AgentTarget is the value snapshot resolved before decoding an Agent mutation.
type AgentTarget struct {
	ID                        int64
	Key                       string
	Builtin                   bool
	TriggerRunMode            string
	TriggerMergeMode          string
	TriggerMaxParallel        int
	TaskTimeoutWrapupMaxTurns int
}

// AgentPrompts holds the stored overrides for a single run. Empty values
// leave the corresponding built-in defaults in effect.
type AgentPrompts struct {
	System                    string
	WrapupPrompt              string
	WrapupMaxTurns            int
	TaskTimeoutWrapupPrompt   string
	TaskTimeoutWrapupMaxTurns int
}

// AgentRunOptions is a construction-time snapshot, not an API response.
type AgentRunOptions struct {
	MaxTurns   int
	RunSeconds int
	WebSearch  WebSearchOptions
}

type AgentCreate struct{ Key, Name, Description string }
type AgentMeta struct{ Name, Description string }
type AgentPromptInput struct{ Template, Note string }
type AgentPreviewInput struct {
	Template string            `json:"template"`
	Sample   map[string]string `json:"sample"`
}
type AgentPreview struct {
	Rendered string `json:"rendered"`
	Error    string `json:"error,omitempty"`
}
type AgentWrapupInput struct {
	Prompt   string `json:"prompt"`
	MaxTurns *int   `json:"max_turns"`
}

// ProfilePresent distinguishes omitted, cleared and bound model profiles.
type AgentConfigPatch struct {
	MaxTurns           *int    `json:"max_turns"`
	RunSeconds         *int    `json:"run_seconds"`
	WebSearch          *bool   `json:"web_search"`
	InteractiveShell   *bool   `json:"interactive_shell"`
	ProfilePresent     bool    `json:"-"`
	LLMProfileID       *int64  `json:"-"`
	TriggerRunMode     *string `json:"trigger_run_mode"`
	TriggerMergeMode   *string `json:"trigger_merge_mode"`
	TriggerMaxParallel *int    `json:"trigger_max_parallel"`
}
type AgentProfileChoice struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Model     string `json:"model"`
	IsDefault bool   `json:"is_default"`
}
type AgentDetail struct {
	Agent                            Agent                `json:"agent"`
	Prompt                           string               `json:"prompt"`
	Variables                        []PromptVar          `json:"variables"`
	Versions                         []PromptVersion      `json:"versions"`
	Visibility                       AgentVisibility      `json:"visibility"`
	LLMProfiles                      []AgentProfileChoice `json:"llm_profiles"`
	WrapupPrompt                     string               `json:"wrapup_prompt"`
	WrapupDefault                    string               `json:"wrapup_default"`
	WrapupMaxTurns                   int                  `json:"wrapup_max_turns"`
	WrapupMaxTurnsDefault            int                  `json:"wrapup_max_turns_default"`
	TaskTimeoutWrapupSupported       bool                 `json:"task_timeout_wrapup_supported"`
	TaskTimeoutWrapupPrompt          string               `json:"task_timeout_wrapup_prompt"`
	TaskTimeoutWrapupDefault         string               `json:"task_timeout_wrapup_default"`
	TaskTimeoutWrapupMaxTurns        int                  `json:"task_timeout_wrapup_max_turns"`
	TaskTimeoutWrapupMaxTurnsDefault int                  `json:"task_timeout_wrapup_max_turns_default"`
}
type AgentWrapupDefaults struct {
	Prompt   string
	MaxTurns int
}

type Agent struct {
	ID               string `json:"id"`
	Key              string `json:"key"`
	Name             string `json:"name"`
	Description      string `json:"description"`
	Role             string `json:"role"`
	Builtin          bool   `json:"builtin"`
	Enabled          bool   `json:"enabled"`
	MaxTurns         int    `json:"max_turns"`
	RunSecs          int    `json:"run_seconds"`
	WebSearch        bool   `json:"web_search"`
	InteractiveShell bool   `json:"interactive_shell"`
	LLMProfileID     *int64 `json:"llm_profile_id"` // 绑定的 LLM 配置;null=跟随任务/全局
	// P3 触发后处理策略(仅自定义 agent 有意义)。
	TriggerRunMode     string `json:"trigger_run_mode"`
	TriggerMergeMode   string `json:"trigger_merge_mode"`
	TriggerMaxParallel int    `json:"trigger_max_parallel"`
	// binding counts (populated only by the list endpoint) — shown on agent cards.
	McpCount   int `json:"mcp_count"`
	SkillCount int `json:"skill_count"`
	ToolCount  int `json:"tool_count"`
}

type PromptVar struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Example     string `json:"example"`
	Source      string `json:"source"`
}

type PromptVersion struct {
	Version   int       `json:"version"`
	Template  string    `json:"template_text"`
	Note      string    `json:"note,omitempty"`
	CreatedAt time.Time `json:"ts"`
}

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
	ToolNames          []string   `json:"tool_names"` // 选中的工具 key 列表(DB 存 JSON 文本)
	LastFire           *time.Time `json:"last_fire,omitempty"`
}

type AgentTriggerInput struct {
	Enabled            bool     `json:"enabled"`
	IntervalSec        int      `json:"interval_sec"`
	OnFinding          bool     `json:"on_finding"`
	OnGoalMet          bool     `json:"on_goal_met"`
	OnTaskTimeout      bool     `json:"on_task_timeout"`
	OnToolCall         bool     `json:"on_tool_call"`
	OnTaskCreate       bool     `json:"on_task_create"`
	IntervalMessage    string   `json:"interval_message"`
	FindingMessage     string   `json:"finding_message"`
	GoalMessage        string   `json:"goal_message"`
	TaskTimeoutMessage string   `json:"task_timeout_message"`
	ToolCallMessage    string   `json:"tool_call_message"`
	TaskCreateMessage  string   `json:"task_create_message"`
	ToolNames          []string `json:"tool_names"`
}
