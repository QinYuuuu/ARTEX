package dto

import "encoding/json"

type Tool struct {
	Key         string          `json:"key"`
	System      bool            `json:"system"`
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"schema"`
	Agents      []string        `json:"agents"`
	Enabled     bool            `json:"enabled"`
	Kind        string          `json:"kind"`
	Exec        json.RawMessage `json:"exec"`
	Deferred    bool            `json:"deferred"`
	Calls       int             `json:"calls"`
}
type ToolUpdate struct {
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"schema"`
	Agents      []string        `json:"agents"`
	Enabled     bool            `json:"enabled"`
}
type CustomToolInput struct {
	Key         string          `json:"key"`
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"schema"`
	Agents      []string        `json:"agents"`
	Enabled     bool            `json:"enabled"`
	Kind        string          `json:"kind"`
	Exec        json.RawMessage `json:"exec"`
	Deferred    bool            `json:"deferred"`
}
type ToolTestInput struct {
	Kind   string          `json:"kind"`
	Exec   json.RawMessage `json:"exec"`
	Params map[string]any  `json:"params"`
}
type ToolTestResult struct {
	Output  string `json:"output"`
	IsError bool   `json:"is_error"`
}
type ToolDefaults struct {
	Key         string
	Description string
	Schema      json.RawMessage
	Agents      []string
}
