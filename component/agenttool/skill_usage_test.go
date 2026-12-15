package agenttool

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/stretchr/testify/require"
)

func TestMeterSkillUsage(t *testing.T) {
	store := mockdb.NewMockUsageStore(t)
	store.EXPECT().InsertSkillUsage(&db.SkillUsage{
		Skill: "missing", AgentKey: "demo", TaskID: 12, ExplorationID: 3, IntentID: 4,
		SessionID: "session", ArgsLen: 5, Found: false,
	}).Return(errors.New("ledger unavailable")).Once()

	calls := 0
	base := actool.Build(actool.Spec{
		Name: "demo",
		Run: func(context.Context, json.RawMessage, *actool.ToolContext) (actool.Result, error) {
			calls++
			return actool.Result{}, nil
		},
	})
	ri := agent.RunInfo{TaskID: 12, ExplorationID: 3, IntentID: 4, SessionID: "session"}
	require.Same(t, base, meterSkillTool(base, nil, nil, "demo", ri))
	require.Same(t, base, meterTool(base, nil, "demo", "demo", ri))
	wrapped := meterSkillTool(base, store, nil, "demo", ri)
	for _, raw := range []string{`{"name":" missing ","args":"hello"}`, `{"name":" "}`, `{`} {
		_, err := wrapped.Call(t.Context(), json.RawMessage(raw), nil)
		require.NoError(t, err)
	}
	require.Equal(t, 3, calls)
}
