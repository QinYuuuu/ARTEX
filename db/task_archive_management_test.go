package db

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

// Supply only the Bun executor to catch accidental use of the legacy SQL pool.
func archiveManagementFixture(t *testing.T) (*DB, TaskStore, TaskArchiveStore) {
	t.Helper()
	d, _ := initTestDB(t)
	return d, NewTaskStoreWithDB(d), NewTaskArchiveStoreWithDB(&DB{Operator: d.Operator})
}

func TestTaskArchiveManagementQueueAndRetry(t *testing.T) {
	d, tasks, store := archiveManagementFixture(t)
	category, err := NewTaskCategoryStoreWithDB(d).Create(t.Context(), "archive")
	require.NoError(t, err)
	task, err := tasks.CreateTaskWithOptions("description", "goal", TaskCreateOptions{Name: "O'Brien", CategoryID: &category.ID})
	require.NoError(t, err)
	_, err = store.QueueTaskArchive(-1)
	require.ErrorIs(t, err, ErrTaskArchiveNotFound)
	_, err = store.QueueTaskArchive(task.ID)
	require.ErrorIs(t, err, ErrTaskArchiveIneligible)
	_, _, err = tasks.EnqueueTask(task.ID, "resume")
	require.NoError(t, err)
	_, err = store.QueueTaskArchive(task.ID)
	require.ErrorIs(t, err, ErrTaskArchiveQueued)
	_, err = tasks.ApplyTaskPause(task.ID)
	require.NoError(t, err)
	_, err = d.BunDB.DB.Exec("UPDATE tasks SET deadline_at=now()+interval '1 hour' WHERE id=$1", task.ID)
	require.NoError(t, err)
	job, err := store.QueueTaskArchive(task.ID)
	require.NoError(t, err)
	require.Equal(t, ArchiveQueued, job.State)
	require.Equal(t, "O'Brien", job.TaskName)
	require.Equal(t, task.Description, job.TaskDescription)
	require.Equal(t, task.Goal, job.TaskGoal)
	require.Equal(t, &category.ID, job.CategoryIDSnapshot)
	require.Equal(t, category.Name, job.CategoryNameSnapshot)
	require.Equal(t, []int64{}, job.SourceTaskIDs)
	require.InDelta(t, 3600, job.RemainingTimeoutSeconds, 10)
	require.JSONEq(t, "[]", string(job.Warnings))
	require.JSONEq(t, "{}", string(job.DataCounts))
	require.JSONEq(t, "{}", string(job.AggregateStats))

	require.NoError(t, store.UpdateTaskArchiveProgress(job.ID, "testing", 101))
	require.NoError(t, store.AppendTaskArchiveWarning(job.ID, "  "))
	require.NoError(t, store.AppendTaskArchiveWarning(job.ID, "it's ok"))
	require.NoError(t, store.AppendTaskArchiveWarning(job.ID, "line\n2"))
	require.Error(t, store.AppendTaskArchiveWarning(job.ID, "x\x00"))
	require.Error(t, store.UpdateTaskArchiveProgress(job.ID, "x\x00", 10))
	again, err := store.QueueTaskArchive(task.ID)
	require.NoError(t, err)
	require.Equal(t, job.ID, again.ID)
	require.Equal(t, job.RequestedAt, again.RequestedAt)
	require.Equal(t, "testing", again.Phase)
	require.Equal(t, 100, again.Progress)
	require.JSONEq(t, `["it's ok","line\n2"]`, string(again.Warnings))
	claimed, err := store.ClaimTaskArchiveJob(t.Context())
	require.NoError(t, err)
	require.Equal(t, Archiving, claimed.State)
	// The conflict update fires the updated_at trigger. Rejection must roll it back.
	_, err = store.QueueTaskArchive(task.ID)
	require.ErrorIs(t, err, ErrTaskArchiveState)
	current, err := store.GetTaskArchive(job.ID)
	require.NoError(t, err)
	require.Equal(t, claimed, current)
	require.NoError(t, store.UpdateTaskArchiveProgress(job.ID, "snapshot", -1))
	require.NoError(t, store.FailTaskArchiveJob(job.ID, Archiving, errors.New("can't write")))
	failed, err := store.GetTaskArchive(job.ID)
	require.NoError(t, err)
	require.Equal(t, ArchiveFailed, failed.State)
	require.Zero(t, failed.Progress)
	require.Equal(t, "can't write", failed.Error)
	_, err = d.BunDB.DB.Exec("UPDATE tasks SET name='changed' WHERE id=$1", task.ID)
	require.NoError(t, err)
	_, err = d.BunDB.DB.Exec("UPDATE task_archives SET requested_at='2000-01-01', format_version=1 WHERE id=$1", job.ID)
	require.NoError(t, err)
	retry, err := store.QueueTaskArchive(task.ID)
	require.NoError(t, err)
	require.Equal(t, job.ID, retry.ID)
	require.Equal(t, ArchiveQueued, retry.State)
	require.Equal(t, "queued", retry.Phase)
	require.Empty(t, retry.Error)
	require.Equal(t, dto.TaskArchiveFormatVersion, retry.FormatVersion)
	require.Equal(t, job.TaskName, retry.TaskName)
	require.Equal(t, again.Warnings, retry.Warnings)
	require.False(t, retry.RequestedAt.Before(job.RequestedAt))
}

func TestTaskArchiveManagementList(t *testing.T) {
	d, tasks, store := archiveManagementFixture(t)
	page, err := store.ListTaskArchives("", "", -1, 101)
	require.NoError(t, err)
	require.Equal(t, TaskArchivePage{Page: 1, Size: 20}, page)
	missing, err := store.GetTaskArchive(-1)
	require.NoError(t, err)
	require.Nil(t, missing)
	_, err = store.IsTaskArchiveRestored(-1)
	require.ErrorIs(t, err, ErrTaskArchiveNotFound)
	var jobs []*TaskArchive
	for _, in := range [][2]string{{"alpha", "other"}, {"beta", "ALPHA target"}, {"alpha", "excluded"}} {
		task, err := tasks.CreateTaskWithOptions(in[1], "goal", TaskCreateOptions{Name: in[0]})
		require.NoError(t, err)
		_, err = tasks.SetStatus(task.ID, "done")
		require.NoError(t, err)
		job, err := store.QueueTaskArchive(task.ID)
		require.NoError(t, err)
		jobs = append(jobs, job)
	}
	_, err = d.BunDB.DB.Exec(`UPDATE task_archives SET requested_at='2025-02-01',sha256='abc',archive_path='file',
        data_counts='{"tasks":1}',aggregate_stats='{"tools":{"one":2}}'`)
	require.NoError(t, err)
	_, err = d.BunDB.DB.Exec("UPDATE task_archives SET state='ready', archived_at='2025-01-01' WHERE id=$1", jobs[2].ID)
	require.NoError(t, err)
	for i, want := range []*TaskArchive{jobs[1], jobs[0]} {
		page, err = store.ListTaskArchives(" Alpha ", " archive_queued ", i+1, 1)
		require.NoError(t, err)
		require.Equal(t, 2, page.Total)
		require.Len(t, page.Items, 1)
		row := page.Items[0]
		require.Equal(t, want.ID, row.ID)
		require.Equal(t, "abc", row.SHA256)
		require.Equal(t, "file", row.ArchivePath)
		require.JSONEq(t, `{"tasks":1}`, string(row.DataCounts))
		require.JSONEq(t, `{"tools":{"one":2}}`, string(row.AggregateStats))
		detail, err := store.GetTaskArchive(row.ID)
		require.NoError(t, err)
		require.Equal(t, row, *detail)
	}
	page, err = store.ListTaskArchives("", "", 1, 20)
	require.NoError(t, err)
	require.Len(t, page.Items, 3)
	require.Equal(t, jobs[2].ID, page.Items[2].ID)
	page, err = store.ListTaskArchives(strconv.FormatInt(jobs[2].TaskID, 10), ArchiveReady, 1, 20)
	require.NoError(t, err)
	require.Equal(t, 1, page.Total)
	page, err = store.ListTaskArchives("", "", 1+(1<<30), 4)
	require.NoError(t, err)
	require.Nil(t, page.Items)
	require.Equal(t, 3, page.Total)
	_, err = store.ListTaskArchives("a\x00", "", 1, 20)
	require.Error(t, err)
}

func TestTaskArchiveManagementDependenciesAndRecovery(t *testing.T) {
	d, tasks, store := archiveManagementFixture(t)
	create := func(sources ...int64) *Task {
		t.Helper()
		task, err := tasks.CreateTaskWithOptions("desc", "goal", TaskCreateOptions{SourceTaskIDs: sources})
		require.NoError(t, err)
		_, err = tasks.ApplyTaskPause(task.ID)
		require.NoError(t, err)
		return task
	}
	a, b := create(), create()
	child := create(a.ID, b.ID)
	_, err := d.BunDB.DB.Exec("UPDATE task_relations SET created_at='2000-01-01' WHERE source_task_id=$1", b.ID)
	require.NoError(t, err)
	_, err = store.QueueTaskArchive(a.ID)
	require.ErrorIs(t, err, ErrTaskArchiveDependent)
	first, err := store.QueueTaskArchive(child.ID)
	require.NoError(t, err)
	require.Equal(t, []int64{b.ID, a.ID}, first.SourceTaskIDs)
	source, err := store.QueueTaskArchive(a.ID)
	require.NoError(t, err)
	_, err = d.BunDB.DB.Exec("UPDATE task_archives SET state='ready'")
	require.NoError(t, err)
	_, err = d.BunDB.DB.Exec("UPDATE tasks SET archived_at=now() WHERE id=$1", a.ID)
	require.NoError(t, err)
	restored, err := store.IsTaskArchiveRestored(source.ID)
	require.NoError(t, err)
	require.False(t, restored)
	restored, err = store.IsTaskArchiveRestored(first.ID)
	require.NoError(t, err)
	require.True(t, restored)
	_, err = store.QueueTaskArchiveDelete(source.ID)
	require.ErrorIs(t, err, ErrTaskArchiveDeleteBlocked)
	queued, err := store.QueueTaskArchiveDelete(first.ID)
	require.NoError(t, err)
	require.Equal(t, first.SourceTaskIDs, queued.SourceTaskIDs)
	_, err = store.QueueTaskArchiveDelete(source.ID)
	require.NoError(t, err)
	_, err = store.QueueTaskArchiveRestore(source.ID)
	require.ErrorIs(t, err, ErrTaskArchiveState)
	_, err = store.QueueTaskArchiveDelete(source.ID)
	require.ErrorIs(t, err, ErrTaskArchiveState)
	// Exercise retry and recovery for both auto-resumable operations.
	_, err = d.BunDB.DB.Exec("UPDATE task_archives SET state=CASE WHEN id=$1 THEN 'deleting' ELSE 'restoring' END", first.ID)
	require.NoError(t, err)
	require.NoError(t, store.FailTaskArchiveJob(first.ID, Deleting, nil))
	require.NoError(t, store.FailTaskArchiveJob(source.ID, Restoring, errors.New("restore")))
	_, err = store.QueueTaskArchiveRestore(first.ID)
	require.ErrorIs(t, err, ErrTaskArchiveState)
	_, err = store.QueueTaskArchiveDelete(source.ID)
	require.ErrorIs(t, err, ErrTaskArchiveState)
	del, err := store.QueueTaskArchiveDelete(first.ID)
	require.NoError(t, err)
	require.Equal(t, DeleteQueued, del.State)
	restore, err := store.QueueTaskArchiveRestore(source.ID)
	require.NoError(t, err)
	require.Equal(t, RestoreQueued, restore.State)
	for _, active := range []string{Deleting, Restoring} {
		claim, err := store.ClaimTaskArchiveJob(t.Context())
		require.NoError(t, err)
		require.Equal(t, active, claim.State)
	}
	require.NoError(t, store.RecoverTaskArchiveJobs())
	require.NoError(t, store.RecoverTaskArchiveJobs())
	for _, expected := range []*TaskArchive{del, restore} {
		row, err := store.GetTaskArchive(expected.ID)
		require.NoError(t, err)
		require.Equal(t, expected.State, row.State)
		require.Equal(t, expected.RequestedAt, row.RequestedAt)
		require.Equal(t, "interrupted", row.Phase)
		require.Empty(t, row.Error)
	}
}

func TestTaskArchiveManagementConcurrentClaims(t *testing.T) {
	d, tasks, store := archiveManagementFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var ids []int64
	for range 5 {
		task, err := tasks.CreateTaskWithOptions("desc", "goal", TaskCreateOptions{})
		require.NoError(t, err)
		_, err = tasks.ApplyTaskPause(task.ID)
		require.NoError(t, err)
		job, err := store.QueueTaskArchive(task.ID)
		require.NoError(t, err)
		ids = append(ids, job.ID)
	}
	// The newest ID has the oldest request. A locked head must be skipped,
	// then win the next claim once released. Other timestamps are tied.
	_, err := d.BunDB.DB.Exec("UPDATE task_archives SET requested_at=CASE WHEN id=$1 THEN '2000-01-01'::timestamptz ELSE now() END", ids[4])
	require.NoError(t, err)
	tx, err := d.Core.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer tx.Rollback()
	var locked int64
	require.NoError(t, tx.NewSelect().Table("task_archives").Column("id").Where("id = ?", ids[4]).For("UPDATE").Scan(ctx, &locked))
	first, err := store.ClaimTaskArchiveJob(ctx)
	require.NoError(t, err)
	require.Equal(t, ids[0], first.ID)
	require.NoError(t, tx.Rollback())
	second, err := store.ClaimTaskArchiveJob(ctx)
	require.NoError(t, err)
	require.Equal(t, locked, second.ID)
	cancelled, stop := context.WithCancel(ctx)
	stop()
	_, err = store.ClaimTaskArchiveJob(cancelled)
	require.ErrorIs(t, err, context.Canceled)

	type result struct {
		item *TaskArchive
		err  error
	}
	const callers = 8
	start, results := make(chan struct{}), make(chan result, callers)
	for range callers {
		go func() {
			<-start
			job, err := store.ClaimTaskArchiveJob(ctx)
			results <- result{job, err}
		}()
	}
	close(start)
	var got []int64
	for range callers {
		r := <-results
		require.NoError(t, r.err)
		if r.item != nil {
			require.Equal(t, Archiving, r.item.State)
			require.Equal(t, "starting", r.item.Phase)
			require.Equal(t, 1, r.item.Progress)
			got = append(got, r.item.ID)
		}
	}
	require.ElementsMatch(t, ids[1:4], got)
	none, err := store.ClaimTaskArchiveJob(ctx)
	require.NoError(t, err)
	require.Nil(t, none)
}

func TestTaskArchiveManagementOuterRollback(t *testing.T) {
	d, tasks, store := archiveManagementFixture(t)
	llmStore := NewLLMStoreWithDB(d)
	require.NoError(t, llmStore.EnsureLLMUsageTable())
	require.NoError(t, llmStore.EnsureLLMRecordsTable())
	task, err := tasks.CreateTaskWithOptions("nested archive", "goal", TaskCreateOptions{})
	require.NoError(t, err)
	_, err = tasks.ApplyTaskPause(task.ID)
	require.NoError(t, err)
	tx, err := d.Core.BeginTx(t.Context(), &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	require.NoError(t, err)
	defer tx.Rollback()
	nested := NewTaskArchiveStoreWithDB(&DB{Operator: Operator{Core: tx}})
	job, err := nested.QueueTaskArchive(task.ID)
	require.NoError(t, err)
	claim, err := nested.ClaimTaskArchiveJob(t.Context())
	require.NoError(t, err)
	require.Equal(t, job.ID, claim.ID)
	require.Equal(t, Archiving, claim.State)
	snapshot := archiveRestoreSnapshot(t, nested, task.ID)
	require.Equal(t, task.ID, snapshot.TaskID)
	current, err := nested.GetTaskArchive(job.ID)
	require.NoError(t, err)
	require.Equal(t, claim, current)
	require.NoError(t, nested.CompleteTaskArchive(job.ID, snapshot, "path", "sha", 10, 5))
	live, err := nested.IsTaskArchiveRestored(job.ID)
	require.NoError(t, err)
	require.False(t, live)
	require.NoError(t, tx.Rollback())
	original, err := tasks.GetTask(task.ID)
	require.NoError(t, err)
	require.NotNil(t, original)
	require.Equal(t, task.Description, original.Description)
	current, err = store.GetTaskArchive(job.ID)
	require.NoError(t, err)
	require.Nil(t, current)
}
