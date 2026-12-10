package db

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestTaskArchiveReadAtomicSnapshot(t *testing.T) {
	d, _ := initTestDB(t)
	require.NoError(t, d.EnsureLLMRecordsTable())
	require.NoError(t, d.EnsureLLMUsageTable())
	tasks := NewTaskStoreWithDB(d)
	task, err := tasks.CreateTaskWithOptions("atomic archive", "fixture", TaskCreateOptions{})
	require.NoError(t, err)
	other, err := tasks.CreateTaskWithOptions("other task", "fixture", TaskCreateOptions{})
	require.NoError(t, err)
	assetID, err := d.Assets().UpsertRootDomain(UpsertRootDomainReq{Domain: "snapshot.example", TaskID: task.ID})
	require.NoError(t, err)
	usage := &LLMUsage{TaskID: fmt.Sprint(task.ID), ExplorationID: task.ExplorationID, InputTokens: 10}
	require.NoError(t, d.InsertLLMUsage(usage))
	count := 2*archiveLLMRecordPageSize + 1
	var wantIDs []int64
	for i := 0; i < count; i++ {
		id := int64(101 + i*2)
		wantIDs = append(wantIDs, id)
		_, err = d.Exec(`INSERT INTO llm_records(id,task_id,ts,raw_request,raw_response,input_tokens) VALUES($1,$2,NULL,NULL,'',0)`, id, fmt.Sprint(task.ID))
		require.NoError(t, err)
	}
	_, err = d.Exec(`INSERT INTO llm_records(id,task_id) VALUES(102,$1)`, fmt.Sprint(other.ID))
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	records := make(chan dto.TaskArchiveLLMRecord)
	done := make(chan struct{})
	var data *TaskArchiveData
	var readErr error
	go func() {
		defer close(done)
		data, readErr = NewTaskArchiveStoreWithDB(d).ReadTaskArchive(ctx, task.ID, records)
	}()
	var gotIDs []int64
	for row := range records {
		if len(gotIDs) == 0 {
			require.Nil(t, row.Ts)
			require.Nil(t, row.RawRequest)
			require.NotNil(t, row.RawResponse)
			require.Empty(t, *row.RawResponse)
			require.NotNil(t, row.InputTokens)
			require.Zero(t, *row.InputTokens)
			require.Nil(t, row.OutputTokens)
			// Commit changes on another connection while the export is between pages.
			require.NoError(t, d.InsertLLMUsage(usage))
			_, err = d.Exec(`DELETE FROM llm_records WHERE id=$1`, wantIDs[len(wantIDs)-1])
			require.NoError(t, err)
			_, err = d.Exec(`INSERT INTO llm_records(id,task_id) VALUES(9999,$1)`, fmt.Sprint(task.ID))
			require.NoError(t, err)
			_, err = d.Exec(`UPDATE assets SET task_ids=array_append(task_ids,$2) WHERE id=$1`, assetID, other.ID)
			require.NoError(t, err)
		}
		gotIDs = append(gotIDs, row.ID)
	}
	<-done
	require.NoError(t, readErr)
	require.Equal(t, wantIDs, gotIDs, "later pages must use the original snapshot")
	require.Equal(t, int64(count), data.LLMRecordCount)
	require.NotNil(t, data.Tables.LLMRecords)
	require.Empty(t, data.Tables.LLMRecords)
	require.Len(t, data.Tables.LLMUsage, 1)
	require.Equal(t, int64(1), data.TokenStatistics.Totals.Calls, "summaries and rows must share the snapshot")
	require.Contains(t, data.ExclusiveAssetIDs, assetID)
	require.Contains(t, data.ExclusiveHosts, "snapshot.example")
	require.Zero(t, d.DB.Stats().InUse, "export must release its connection")
	live, err := NewTaskArchiveStoreWithDB(d).ReadTaskArchive(t.Context(), task.ID, nil)
	require.NoError(t, err)
	require.Equal(t, int64(2), live.TokenStatistics.Totals.Calls)
	require.NotContains(t, live.ExclusiveAssetIDs, assetID)
	require.Len(t, live.Tables.LLMRecords, count)
	require.Equal(t, int64(9999), live.Tables.LLMRecords[count-1].ID)
}

func TestTaskArchiveReadCancellationClosesChannelAndTransaction(t *testing.T) {
	d, _ := initTestDB(t)
	require.NoError(t, d.EnsureLLMRecordsTable())
	require.NoError(t, d.EnsureLLMUsageTable())
	task, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("cancel archive", "fixture", TaskCreateOptions{})
	require.NoError(t, err)
	for i := 0; i < 3; i++ {
		require.NoError(t, d.InsertLLMRecord(&LLMRecord{TaskID: fmt.Sprint(task.ID)}))
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	records := make(chan dto.TaskArchiveLLMRecord)
	done := make(chan struct{})
	var data *TaskArchiveData
	var readErr error
	go func() {
		defer close(done)
		data, readErr = NewTaskArchiveStoreWithDB(d).ReadTaskArchive(ctx, task.ID, records)
	}()
	select {
	case _, ok := <-records:
		require.True(t, ok)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("canceled export remained blocked")
	}
	require.ErrorIs(t, readErr, context.Canceled)
	require.Nil(t, data)
	_, ok := <-records
	require.False(t, ok)
	require.Eventually(t, func() bool { return d.DB.Stats().InUse == 0 }, time.Second, time.Millisecond)
	// A subsequent operation must still be able to use the shared pool.
	_, err = NewTaskArchiveStoreWithDB(d).ReadTaskArchive(t.Context(), task.ID, nil)
	require.NoError(t, err)
}

func TestTaskArchiveReadFailureClosesChannel(t *testing.T) {
	records := make(chan dto.TaskArchiveLLMRecord)
	data, err := NewTaskArchiveStoreWithDB(nil).ReadTaskArchive(t.Context(), 1, records)
	require.ErrorIs(t, err, ErrDBUninitialized)
	require.Nil(t, data)
	_, ok := <-records
	require.False(t, ok)
}
