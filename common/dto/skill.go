package dto

import "time"

type SkillFileNode struct {
	Name          string   `json:"name"`
	Description   string   `json:"description,omitempty"`
	License       string   `json:"license,omitempty"`
	Compatibility string   `json:"compatibility,omitempty"`
	MCPs          []string `json:"mcps,omitempty"`
	Files         []string `json:"files"`
	// Usage ledger (db/skill_usage.go). Calls is 0 and LastUsed nil for a skill that
	// was never invoked — the ledger only has rows for skills agents actually loaded.
	Calls    int        `json:"calls"`
	Tasks    int        `json:"tasks"`
	Agents   []string   `json:"usage_agents"`
	LastUsed *time.Time `json:"last_used,omitempty"`
}

type SkillList struct {
	Skills   []SkillFileNode `json:"skills"`
	ReadOnly bool            `json:"read_only"`
}
type SkillCreate struct {
	Name          string   `json:"name"`
	Description   string   `json:"description"`
	License       string   `json:"license"`
	Compatibility string   `json:"compatibility"`
	MCPs          []string `json:"mcps"`
	Instructions  string   `json:"instructions"`
}
type SkillMeta struct {
	MCPs          *[]string `json:"mcps"`
	Description   *string   `json:"description"`
	License       *string   `json:"license"`
	Compatibility *string   `json:"compatibility"`
}
type SkillUpload struct {
	Filename  string
	Data      []byte
	Overwrite bool
}
type SkillInstalled struct {
	Name  string `json:"name"`
	Files int    `json:"files"`
}
type SkillFile struct {
	Content string `json:"content"`
	File    string `json:"file"`
}
type SkillCall struct {
	TS        time.Time `json:"ts"`
	AgentKey  string    `json:"agent_key"`
	TaskID    int64     `json:"task_id"`
	SessionID string    `json:"session_id"`
	ArgsLen   int       `json:"args_len"`
}
