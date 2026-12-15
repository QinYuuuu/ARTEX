package db

import (
	"fmt"
	"slices"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func archiveRestoreSnapshot(t *testing.T, store TaskArchiveStore, taskID int64) *dto.TaskArchiveSnapshot {
	t.Helper()
	data, err := store.ReadTaskArchive(t.Context(), taskID, nil)
	require.NoError(t, err)
	return &dto.TaskArchiveSnapshot{
		FormatVersion: dto.TaskArchiveFormatVersion, TaskID: data.TaskID, ExplorationID: data.ExplorationID,
		Tables: data.Tables, ExclusiveAssetIDs: data.ExclusiveAssetIDs, SourceTaskIDs: data.SourceTaskIDs,
	}
}

func TestTaskArchiveWriteDependencyRechecks(t *testing.T) {
	d, tasks, store := archiveManagementFixture(t)
	llmStore := NewLLMStoreWithDB(d)
	require.NoError(t, llmStore.EnsureLLMUsageTable())
	require.NoError(t, llmStore.EnsureLLMRecordsTable())
	source, err := tasks.CreateTaskWithOptions("source", "goal", TaskCreateOptions{})
	require.NoError(t, err)
	child, err := tasks.CreateTaskWithOptions("child", "goal", TaskCreateOptions{SourceTaskIDs: []int64{source.ID}})
	require.NoError(t, err)
	for _, task := range []*Task{child, source} {
		_, err = tasks.ApplyTaskPause(task.ID)
		require.NoError(t, err)
		_, err = store.QueueTaskArchive(task.ID)
		require.NoError(t, err)
	}
	claim := func(taskID int64, state string) *TaskArchive {
		t.Helper()
		job, err := store.ClaimTaskArchiveJob(t.Context())
		require.NoError(t, err)
		require.NotNil(t, job)
		require.Equal(t, taskID, job.TaskID)
		require.Equal(t, state, job.State)
		return job
	}
	childJob := claim(child.ID, Archiving)
	sourceJob := claim(source.ID, Archiving)
	childSnapshot := archiveRestoreSnapshot(t, store, child.ID)
	sourceSnapshot := archiveRestoreSnapshot(t, store, source.ID)
	complete := func(job *TaskArchive, snapshot *dto.TaskArchiveSnapshot) error {
		return store.CompleteTaskArchive(job.ID, snapshot, "path", "sha", 10, 5)
	}
	require.ErrorIs(t, complete(sourceJob, childSnapshot), ErrTaskArchiveState)
	require.ErrorIs(t, complete(sourceJob, sourceSnapshot), ErrTaskArchiveDependent)
	require.NoError(t, complete(childJob, childSnapshot))
	require.NoError(t, complete(sourceJob, sourceSnapshot))
	require.ErrorIs(t, store.CompleteTaskArchiveRestore(sourceJob.ID), ErrTaskArchiveState)
	require.ErrorIs(t, store.DeleteTaskArchiveStub(sourceJob.ID), ErrTaskArchiveState)
	for _, job := range []*TaskArchive{childJob, sourceJob} {
		_, err = store.QueueTaskArchiveDelete(job.ID)
		require.NoError(t, err)
	}
	claim(child.ID, Deleting)
	claim(source.ID, Deleting)

	// Both jobs have been claimed, but the child still needs the source.
	tx, err := d.Core.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer tx.Rollback()
	nested := NewTaskArchiveStoreWithDB(&DB{Operator: Operator{Core: tx}})
	require.ErrorIs(t, nested.DeleteTaskArchiveStub(sourceJob.ID), ErrTaskArchiveDeleteBlocked)
	for _, job := range []*TaskArchive{childJob, sourceJob} {
		require.NoError(t, nested.DeleteTaskArchiveStub(job.ID))
		current, err := nested.GetTaskArchive(job.ID)
		require.NoError(t, err)
		require.Nil(t, current)
	}
	require.NoError(t, tx.Rollback())
	for _, job := range []*TaskArchive{childJob, sourceJob} {
		current, err := store.GetTaskArchive(job.ID)
		require.NoError(t, err)
		require.NotNil(t, current)
		require.Equal(t, Deleting, current.State)
		require.NoError(t, store.DeleteTaskArchiveStub(job.ID))
	}
	var count int
	require.NoError(t, d.BunDB.DB.QueryRow("SELECT count(*) FROM explorations WHERE id IN ($1, $2)", child.ExplorationID, source.ExplorationID).Scan(&count))
	require.Zero(t, count)
}

func TestTaskArchiveRestoreAssetOwnershipAndRollback(t *testing.T) {
	d, tasks, store := archiveManagementFixture(t)
	llmStore := NewLLMStoreWithDB(d)
	require.NoError(t, llmStore.EnsureLLMUsageTable())
	require.NoError(t, llmStore.EnsureLLMRecordsTable())
	task, err := tasks.CreateTaskWithOptions("original", "goal", TaskCreateOptions{Name: "O'Brien"})
	require.NoError(t, err)
	_, err = tasks.ApplyTaskPause(task.ID)
	require.NoError(t, err)
	other, err := tasks.CreateTaskWithOptions("other", "goal", TaskCreateOptions{})
	require.NoError(t, err)
	add := func(domain string, taskID int64) int64 {
		t.Helper()
		id, err := NewAssetStoreWithDB(d).UpsertRootDomain(UpsertRootDomainReq{Domain: domain, TaskID: taskID})
		require.NoError(t, err)
		return id
	}
	shared := add("shared.example", task.ID)
	occupied := add("original.example", task.ID)
	var nodeID int64
	require.NoError(t, d.BunDB.DB.QueryRow(`INSERT INTO exploration_nodes(exploration_id,kind,state,payload)
        VALUES($1,'intent','done',jsonb_build_object('asset_ids',jsonb_build_array($2::bigint))) RETURNING id`, task.ExplorationID, occupied).Scan(&nodeID))
	_, err = d.BunDB.DB.Exec("INSERT INTO exploration_anchors(node_id,asset_id) VALUES($1,$2)", nodeID, occupied)
	require.NoError(t, err)
	_, err = store.QueueTaskArchive(task.ID)
	require.NoError(t, err)
	job, err := store.ClaimTaskArchiveJob(t.Context())
	require.NoError(t, err)
	snapshot := archiveRestoreSnapshot(t, store, task.ID)
	require.ElementsMatch(t, []int64{shared, occupied}, snapshot.ExclusiveAssetIDs)
	// The snapshot is stale by the time compaction runs.
	require.Equal(t, shared, add("shared.example", other.ID))
	require.Error(t, store.CompleteTaskArchive(job.ID, snapshot, "invalid\x00path", "sha", 10, 5))
	require.NoError(t, store.CompleteTaskArchive(job.ID, snapshot, "it's archived", "sha", 10, 5))
	_, err = d.BunDB.DB.Exec("INSERT INTO assets(id,type,domain) VALUES($1,'root_domain','owner.example')", occupied)
	require.NoError(t, err)
	_, err = store.QueueTaskArchiveRestore(job.ID)
	require.NoError(t, err)
	_, err = store.ClaimTaskArchiveJob(t.Context())
	require.NoError(t, err)

	tx, err := d.Core.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer tx.Rollback()
	nested := NewTaskArchiveStoreWithDB(&DB{Operator: Operator{Core: tx}})
	invalid := *snapshot
	require.Len(t, snapshot.Tables.TaskAssetLinks, 2)
	invalid.Tables.TaskAssetLinks = slices.Clone(snapshot.Tables.TaskAssetLinks)
	invalid.Tables.TaskAssetLinks[0].AssetID = -1
	_, err = nested.RestoreTaskArchive(job.ID, &invalid, 90)
	require.ErrorContains(t, err, "restore task_asset_links")
	var intact bool
	require.NoError(t, tx.QueryRow(`SELECT task_ids = ARRAY[?::bigint] AND NOT EXISTS
        (SELECT 1 FROM assets WHERE domain='original.example') FROM assets WHERE id=?`, other.ID, shared).Scan(&intact))
	require.True(t, intact)
	restored, err := nested.IsTaskArchiveRestored(job.ID)
	require.NoError(t, err)
	require.False(t, restored)
	warnings, err := nested.RestoreTaskArchive(job.ID, snapshot, 90)
	require.NoError(t, err)
	var mapped int64
	require.NoError(t, tx.QueryRow(`SELECT a.id FROM assets a JOIN exploration_anchors e ON e.asset_id=a.id
        JOIN exploration_nodes n ON n.id=e.node_id JOIN task_asset_links l ON l.asset_id=a.id
        WHERE n.id=? AND (n.payload->'asset_ids'->>0)::bigint=a.id AND l.task_id=? AND a.domain='original.example'`, nodeID, task.ID).Scan(&mapped))
	require.NotEqual(t, occupied, mapped)
	require.Equal(t, []string{fmt.Sprintf("资产 ID %d 已被占用，恢复为 %d", occupied, mapped)}, warnings)
	require.Equal(t, occupied, snapshot.Tables.ExplorationAnchors[0].AssetID)
	require.NoError(t, tx.QueryRow(`SELECT task_ids=ARRAY[?::bigint,?::bigint] FROM assets WHERE id=?`, other.ID, task.ID, shared).Scan(&intact))
	require.True(t, intact)
	var seconds int
	require.NoError(t, tx.QueryRow("SELECT extract(epoch FROM deadline_at-now())::int FROM tasks WHERE id=? AND paused AND NOT queued", task.ID).Scan(&seconds))
	require.Equal(t, 90, seconds)
	require.NoError(t, nested.CompleteTaskArchiveRestore(job.ID))
	require.NoError(t, tx.Rollback())
	restored, err = store.IsTaskArchiveRestored(job.ID)
	require.NoError(t, err)
	require.False(t, restored)
}
