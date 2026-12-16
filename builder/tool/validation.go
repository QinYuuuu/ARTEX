// Package tool validates custom tools, renders parameters and executes HTTP requests.
package tool

import (
	"encoding/json"
	"regexp"
)

var toolKey = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// ValidCustomKey expects a key with surrounding whitespace removed.
func ValidCustomKey(key string) bool { return toolKey.MatchString(key) }

func ValidCustomKind(kind string) bool {
	switch kind {
	case "command", "script", "http", "shell":
		return true
	}
	return false
}

// ValidCustomSchema requires a nonempty properties object only for HTTP tools.
func ValidCustomSchema(kind string, raw json.RawMessage) bool {
	if kind != "http" {
		return true
	}
	var schema map[string]any
	if json.Unmarshal(raw, &schema) != nil {
		return false
	}
	props, _ := schema["properties"].(map[string]any)
	return len(props) > 0
}
