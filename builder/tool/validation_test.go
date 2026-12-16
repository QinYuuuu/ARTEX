package tool

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCustomKey(t *testing.T) {
	for _, key := range []string{"a", "tool_2"} {
		require.True(t, ValidCustomKey(key), key)
	}
	for _, key := range []string{"", "Upper", "_tool", "1tool", "tool-key", " tool "} {
		require.False(t, ValidCustomKey(key), key)
	}
}

func TestCustomKindAndSchema(t *testing.T) {
	for _, kind := range []string{"command", "script", "shell"} {
		require.True(t, ValidCustomKind(kind), kind)
		require.True(t, ValidCustomSchema(kind, nil), kind)
	}
	require.False(t, ValidCustomKind("unknown"))
	require.True(t, ValidCustomKind("http"))
	for _, raw := range []string{"", "{", "null", "{}", `{"properties":[]}`, `{"properties":{}}`} {
		require.False(t, ValidCustomSchema("http", json.RawMessage(raw)), raw)
	}
	require.True(t, ValidCustomSchema("http", json.RawMessage(`{"properties":{"url":{"type":"string"}}}`)))
}
