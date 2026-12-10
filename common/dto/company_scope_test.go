package dto

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCompanyScopeInputsAcceptStructuredAndLegacyRules(t *testing.T) {
	var inputs CompanyScopeInputs
	if err := json.Unmarshal([]byte(`[
		"example.com",
		{"kind":"icp","value":"京 ICP备 123号"},
		{"kind":"keyword","value":"Acme Security"}
	]`), &inputs); err != nil {
		t.Fatal(err)
	}
	if len(inputs) != 3 {
		t.Fatalf("input count=%d want 3", len(inputs))
	}
	if inputs[0].Kind != "" || inputs[0].Value != "example.com" {
		t.Fatalf("legacy rule changed: %+v", inputs[0])
	}
	if inputs[1].Kind != "icp" || inputs[2].Kind != "keyword" {
		t.Fatalf("structured rules changed: %+v", inputs)
	}
}

func TestCompanyScopeInputsEmptyAndInvalid(t *testing.T) {
	for _, input := range []string{"null", "[]"} {
		var scopes CompanyScopeInputs
		require.NoError(t, json.Unmarshal([]byte(input), &scopes))
		require.NotNil(t, scopes)
		require.Empty(t, scopes)
	}
	for _, input := range []string{`{}`, `[42]`, `[true]`, `[{"kind":42}]`} {
		var scopes CompanyScopeInputs
		require.Error(t, json.Unmarshal([]byte(input), &scopes))
	}
	var scopes CompanyScopeInputs
	require.NoError(t, json.Unmarshal([]byte(`[null,{},""]`), &scopes))
	require.Equal(t, CompanyScopeInputs{{}, {}, {}}, scopes)
}
