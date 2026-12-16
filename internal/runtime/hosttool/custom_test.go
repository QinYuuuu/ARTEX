package hosttool

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEnsureSchema(t *testing.T) {
	// empty → thin {args:string}
	m := ensureSchema(nil)
	props, _ := m["properties"].(map[string]any)
	if _, ok := props["args"]; !ok {
		t.Fatalf("empty schema should default to args: %v", m)
	}
	// non-empty → passthrough
	raw := json.RawMessage(`{"type":"object","properties":{"target":{"type":"string"}}}`)
	m2 := ensureSchema(raw)
	p2, _ := m2["properties"].(map[string]any)
	if _, ok := p2["target"]; !ok {
		t.Fatalf("non-empty schema should pass through: %v", m2)
	}
}

func TestCustomResultCapturesLargeOutputAndForwardsErrors(t *testing.T) {
	big := strings.Repeat("x", 40000)
	res, err := customResult(nil, big, nil)
	require.NoError(t, err)
	require.False(t, res.IsError)
	require.NotEmpty(t, res.Flatten())
	require.Less(t, len(res.Flatten()), len(big))
	res, err = customResult(nil, "", errors.New("failed"))
	require.NoError(t, err)
	require.True(t, res.IsError)
	require.Contains(t, res.Flatten(), "failed")
}
