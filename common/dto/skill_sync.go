package dto

import "time"

// SkillGitSource configures skill distribution and optional bot pushes. URL
// credentials take precedence over token environment variables; skillsync strips
// them from API responses, Git arguments and persisted remote URLs.
type SkillGitSource struct {
	Enabled         bool   `json:"enabled"`
	URL             string `json:"url"`
	Branch          string `json:"branch"`
	IntervalSeconds int    `json:"interval_seconds"`
	TokenEnv        string `json:"token_env,omitempty"`
	PushEnabled     bool   `json:"push_enabled"`
	PushTokenEnv    string `json:"push_token_env,omitempty"`
}

type SkillSnapshot struct {
	URL       string `json:"url"`
	Branch    string `json:"branch"`
	Commit    string `json:"commit"`
	Directory string `json:"directory"`
}

type SkillSyncStatus struct {
	Config      SkillGitSource `json:"config"`
	ConfigError string         `json:"config_error,omitempty"`
	Running     bool           `json:"running"`
	Managed     bool           `json:"managed"`
	SkillRoot   string         `json:"skill_root"`
	Current     *SkillSnapshot `json:"current,omitempty"`
	LastAttempt *time.Time     `json:"last_attempt,omitempty"`
	LastSuccess *time.Time     `json:"last_success,omitempty"`
	LastError   string         `json:"last_error,omitempty"`
}

// SkillFileChange edits one file below a skill directory. A nil Content is required
// for deletions; an empty string is a legitimate replacement for other files.
type SkillFileChange struct {
	Path       string  `json:"path"`
	Content    *string `json:"content,omitempty"`
	Delete     bool    `json:"delete,omitempty"`
	Executable *bool   `json:"executable,omitempty"`
}

type SkillChangeSet struct {
	BaseCommit string            `json:"base_commit"`
	Message    string            `json:"message"`
	Files      []SkillFileChange `json:"files"`
}

type SkillPushResult struct {
	Branch       string `json:"branch"`
	BaseCommit   string `json:"base_commit"`
	Commit       string `json:"commit,omitempty"`
	RemoteCommit string `json:"remote_commit,omitempty"`
	Published    bool   `json:"published"`
	Conflict     bool   `json:"conflict"`
	DraftPath    string `json:"draft_path,omitempty"`
}
