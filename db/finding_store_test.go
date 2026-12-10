package db_test

import (
	"encoding/json"
	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestFindingStoreMirrorsEditsAndDeletesOriginAtomically(t *testing.T) {
	pg := tests.InitTestDB(t)
	tasks := db.NewTaskStoreWithDB(pg)
	task, err := tasks.CreateTaskWithOptions("fixture", "stored record", db.TaskCreateOptions{})
	require.NoError(t, err)
	exploration := pg.Exploration(task.ExplorationID)
	node, err := exploration.AddNode(db.KindFinding, map[string]any{"severity": "low", "summary": "fixture"}, 0, "confirmed", "fixture", nil)
	require.NoError(t, err)
	id, err := pg.AddFinding(task.ID, node, "fixture", "name", "low", "summary", "evidence", "fixture", nil)
	require.NoError(t, err)
	store := db.NewFindingStoreWithDB(pg)
	before, found, _, err := store.SetFindingStatusWithNotify(t.Context(), id, "confirmed")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "pending", before)
	n, err := store.SetFindingSeverity(id, "high")
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	n, err = store.SetFindingName(id, "edited")
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	row, err := store.GetFinding(id)
	require.NoError(t, err)
	require.Equal(t, "confirmed", row.Status)
	require.Equal(t, "high", row.Severity)
	require.Equal(t, "edited", row.Name)
	origin, err := exploration.GetNode(node)
	require.NoError(t, err)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(origin.Payload, &payload))
	require.Equal(t, "high", payload["severity"])
	require.Equal(t, "edited", payload["name"])
	rows, total, err := store.ListFindingsPage(db.FindingFilter{Status: "confirmed"}, 1, 20)
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, rows, 1)
	n, err = store.DeleteFinding(id)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	row, err = store.GetFinding(id)
	require.NoError(t, err)
	require.Nil(t, row)
	origin, err = exploration.GetNode(node)
	require.NoError(t, err)
	require.Nil(t, origin)
}
