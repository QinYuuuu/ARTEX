package db_test

import (
	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestExplorationQueryStoreSharesPoolAndDirectSources(t *testing.T) {
	pg := tests.InitTestDB(t)
	tasks := db.NewTaskStoreWithDB(pg)
	source, err := tasks.CreateTaskWithOptions("source", "query fixture", db.TaskCreateOptions{})
	require.NoError(t, err)
	task, err := tasks.CreateTaskWithOptions("current", "query fixture", db.TaskCreateOptions{SourceTaskIDs: []int64{source.ID}})
	require.NoError(t, err)
	sourceStore := pg.Exploration(source.ExplorationID)
	nodeID, err := sourceStore.AddNode(db.KindFact, map[string]any{"summary": "historical fixture"}, 0, "confirmed", "fixture", nil)
	require.NoError(t, err)
	reader := db.NewExplorationQueryStoreWithDB(pg, task.ExplorationID)
	sources, err := reader.Sources()
	require.NoError(t, err)
	require.Len(t, sources, 1)
	require.Equal(t, source.ID, sources[0].TaskID)
	nodes, err := sources[0].Store.Nodes(2000)
	require.NoError(t, err)
	found := false
	for _, n := range nodes {
		if n.ID == nodeID {
			found = true
		}
	}
	require.True(t, found)
	// A second facade observes writes committed through the original pool.
	activityID, err := pg.Exploration(task.ExplorationID).AppendActivity(db.Activity{Kind: "fixture", Summary: "read fixture"})
	require.NoError(t, err)
	second := db.NewExplorationQueryStoreWithDB(pg, task.ExplorationID)
	rows, cursor, err := second.ActivityList(nil, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, activityID, cursor)
	detail, err := reader.ActivityDetailWithSources(activityID)
	require.NoError(t, err)
	require.Empty(t, detail)
	sessions, err := reader.ListMainSessions()
	require.NoError(t, err)
	require.Len(t, sessions, 1)
	require.Zero(t, sessions[0].Seq)
}
