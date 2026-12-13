package db_test

import (
	"testing"

	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestUsageStoreOptionalFields(t *testing.T) {
	require.Nil(t, db.NewUsageStoreWithDB(nil))
	pg := tests.InitTestDB(t)
	store := db.NewUsageStoreWithDB(pg)
	require.NoError(t, store.InsertSkillUsage(&db.SkillUsage{Skill: "demo"}))
	require.NoError(t, store.InsertToolUsage(&db.ToolUsage{ToolKey: "demo"}))
	for _, table := range []string{"skill_usage", "tool_usage"} {
		var empty bool
		err := pg.Core.NewSelect().Table(table).
			ColumnExpr("agent_key IS NULL AND session_id IS NULL AND task_id IS NULL AND exploration_id IS NULL AND intent_id IS NULL").
			Scan(t.Context(), &empty)
		require.NoError(t, err)
		require.True(t, empty, table)
	}
}
