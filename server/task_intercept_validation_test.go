package server

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTaskInterceptSharedAssetValidation(t *testing.T) {
	for _, action := range []string{"", "block", "allow"} {
		rules, err := buildTaskInterceptRules([]taskInterceptRuleReq{{Enabled: true, Action: action, Kind: "exact_ip", Pattern: " 192.0.2.1 ", Note: " note "}})
		require.NoError(t, err)
		require.Len(t, rules, 1)
		if action == "" {
			action = "block"
		}
		require.Equal(t, action, rules[0].Action)
		require.Equal(t, "192.0.2.1", rules[0].Pattern)
		require.Equal(t, " note ", rules[0].Note)
	}
	_, err := buildTaskInterceptRules([]taskInterceptRuleReq{{Kind: "exact_ip", Pattern: "bad"}})
	require.EqualError(t, err, "exact_ip 不是有效 IP 地址：bad")
	_, err = buildTaskInterceptRules([]taskInterceptRuleReq{{Action: "invalid"}})
	require.EqualError(t, err, "action 必须是 block 或 allow")
}
