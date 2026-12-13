package db

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSkillStoreQueries(t *testing.T) {
	d, _ := initTestDB(t)
	ledger := NewUsageStoreWithDB(d)
	store := d.Skills()
	require.NoError(t, ledger.InsertSkillUsage(&SkillUsage{Skill: "demo", AgentKey: "worker", TaskID: 42, SessionID: "session", ArgsLen: 12, Found: true}))
	require.NoError(t, ledger.InsertSkillUsage(&SkillUsage{Skill: "demo", Found: false}))
	require.NoError(t, ledger.InsertSkillUsage(&SkillUsage{Skill: "demo", Found: true}))
	calls, err := store.RecentSkillCalls(t.Context(), "demo", 0)
	require.NoError(t, err)
	require.Len(t, calls, 2)
	require.False(t, calls[0].TS.IsZero())
	require.Equal(t, "", calls[0].AgentKey)
	require.EqualValues(t, 0, calls[0].TaskID)
	require.Equal(t, "worker", calls[1].AgentKey)
	require.EqualValues(t, 42, calls[1].TaskID)
	require.Equal(t, "session", calls[1].SessionID)
	require.Equal(t, 12, calls[1].ArgsLen)
	limited, err := store.RecentSkillCalls(t.Context(), "demo", 1)
	require.NoError(t, err)
	require.Len(t, limited, 1)
	empty, err := store.RecentSkillCalls(t.Context(), "unknown", 0)
	require.NoError(t, err)
	require.NotNil(t, empty)
	require.Empty(t, empty)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = store.RecentSkillCalls(ctx, "demo", 1)
	require.Error(t, err)
	_, err = d.Exec(`INSERT INTO agent_skill_visibility(agent_id,skill_name,enabled) SELECT id,'demo',true FROM agents LIMIT 1`)
	require.NoError(t, err)
	_, err = d.Exec(`INSERT INTO agent_skill_visibility(agent_id,skill_name,enabled) SELECT id,'other',true FROM agents LIMIT 1`)
	require.NoError(t, err)
	require.NoError(t, store.DeleteSkillVisibility(t.Context(), "demo"))
	var count int
	require.NoError(t, d.QueryRow(`SELECT COUNT(*) FROM agent_skill_visibility WHERE skill_name='demo'`).Scan(&count))
	require.Zero(t, count)
	require.NoError(t, d.QueryRow(`SELECT COUNT(*) FROM agent_skill_visibility WHERE skill_name='other'`).Scan(&count))
	require.Equal(t, 1, count)
}
