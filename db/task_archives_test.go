package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestTaskArchiveStoreUninitialized(t *testing.T) {
	for name, connection := range map[string]*DB{"nil": nil, "empty": {}} {
		t.Run(name, func(t *testing.T) {
			store := NewTaskArchiveStoreWithDB(connection)
			checks := map[string]func() error{
				"read": func() error {
					_, err := store.GetTaskArchive(1)
					return err
				},
				"list": func() error {
					_, err := store.ListTaskArchives("", "", 1, 20)
					return err
				},
				"queue transaction": func() error {
					_, err := store.QueueTaskArchive(1)
					return err
				},
				"claim transaction": func() error {
					_, err := store.ClaimTaskArchiveJob(t.Context())
					return err
				},
				"snapshot transaction": func() error {
					_, err := store.ReadTaskArchive(t.Context(), 1, nil)
					return err
				},
				"restore transaction": func() error {
					_, err := store.RestoreTaskArchive(1, &dto.TaskArchiveSnapshot{FormatVersion: dto.TaskArchiveFormatVersion}, 0)
					return err
				},
				"update": func() error { return store.UpdateTaskArchiveProgress(1, "queued", 0) },
				"delete": func() error { return store.DeleteTaskArchiveStub(1) },
			}
			for name, check := range checks {
				t.Run(name, func(t *testing.T) {
					if err := check(); !errors.Is(err, ErrDBUninitialized) {
						t.Fatalf("error = %v, want ErrDBUninitialized", err)
					}
				})
			}
		})
	}
}

func TestTaskArchiveRejectsInvalidStreamMetadata(t *testing.T) {
	llmRecordsPath := dto.TaskArchiveLLMRecordsPath
	wrongPath := "database/unknown.ndjson"
	invalidSnapshots := []*dto.TaskArchiveSnapshot{
		{FormatVersion: dto.TaskArchiveLegacyFormatVersion, StreamedTables: dto.TaskArchiveStreamedTables{LLMRecords: &llmRecordsPath}},
		{FormatVersion: dto.TaskArchiveFormatVersion, StreamedTables: dto.TaskArchiveStreamedTables{LLMRecords: &wrongPath}},
	}
	for _, snapshot := range invalidSnapshots {
		if _, err := NewTaskArchiveStoreWithDB((&DB{})).RestoreTaskArchive(1, snapshot, 0); !errors.Is(err, ErrTaskArchiveFormatMismatch) {
			t.Fatalf("invalid streamed table metadata returned %v", err)
		}
	}
}

func TestTaskArchiveBlockersIgnoreQueuedDependents(t *testing.T) {
	d, _ := initTestDB(t)
	source, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("archive blocker source", "source", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	dependent, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("archive blocker dependent", "dependent", TaskCreateOptions{
		SourceTaskIDs: []int64{source.ID},
	})
	if err != nil {
		_, _ = NewTaskStoreWithDB(d).DeleteTaskCascadePrepared(source.ID, false, false, false, nil)
		t.Fatal(err)
	}

	blockers, err := NewTaskArchiveStoreWithDB(d).TaskArchiveBlockers()
	if err != nil {
		t.Fatal(err)
	}
	if blockers[source.ID] != dependent.ID {
		t.Fatalf("source blocker=%d, want dependent %d", blockers[source.ID], dependent.ID)
	}
	if _, err := NewTaskStoreWithDB(d).ApplyTaskPause(dependent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := NewTaskArchiveStoreWithDB(d).QueueTaskArchive(dependent.ID); err != nil {
		t.Fatal(err)
	}
	blockers, err = NewTaskArchiveStoreWithDB(d).TaskArchiveBlockers()
	if err != nil {
		t.Fatal(err)
	}
	if blocker := blockers[source.ID]; blocker != 0 {
		t.Fatalf("queued dependent must not block source, got %d", blocker)
	}
}

func TestRecoverInterruptedArchiveRequiresManualRetry(t *testing.T) {
	d, _ := initTestDB(t)
	task, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("interrupted archive", "must not restart automatically", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewTaskStoreWithDB(d).ApplyTaskPause(task.ID); err != nil {
		t.Fatal(err)
	}
	queued, err := NewTaskArchiveStoreWithDB(d).QueueTaskArchive(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.BunDB.DB.Exec(`UPDATE task_archives SET state=$2,phase='snapshot_database',progress=10 WHERE id=$1`, queued.ID, Archiving); err != nil {
		t.Fatal(err)
	}
	if err := NewTaskArchiveStoreWithDB(d).RecoverTaskArchiveJobs(); err != nil {
		t.Fatal(err)
	}
	recovered, err := NewTaskArchiveStoreWithDB(d).GetTaskArchive(queued.ID)
	if err != nil {
		t.Fatal(err)
	}
	if recovered == nil || recovered.State != ArchiveFailed || recovered.Phase != "interrupted" || recovered.Error == "" {
		t.Fatalf("recovered archive=%+v, want explicit-retry failure", recovered)
	}
}

func TestArchiveRestoreReferenceErrors(t *testing.T) {
	d, _ := initTestDB(t)
	tx, err := d.Core.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}

	referenceID := int64(1)
	for name, restore := range map[string]func() error{
		"task": func() error {
			_, err := restoreArchivedTask(t.Context(), tx, &dto.TaskArchiveSnapshot{Tables: dto.TaskArchiveTables{Tasks: []dto.TaskArchiveTask{{ID: 1, CategoryID: &referenceID}}}}, 1, 1, 0)
			return err
		},
		"asset company": func() error {
			_, _, err := restoreArchiveAssets(t.Context(), tx, 1, []dto.TaskArchiveAsset{{ID: 1, CompanyID: &referenceID}})
			return err
		},
		"task relation": func() error {
			_, err := restoreTaskRelations(t.Context(), tx, 1, []dto.TaskArchiveTaskRelation{{SourceTaskID: 1}})
			return err
		},
		"scope company": func() error {
			_, err := restoreTaskScopes(t.Context(), tx, []dto.TaskArchiveTaskScope{{CompanyID: &referenceID}})
			return err
		},
		"LLM profile": func() error {
			_, err := restoreTaskLLMProfiles(t.Context(), tx, []dto.TaskArchiveTaskLLMProfile{{ProfileID: 1}})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := restore(); !errors.Is(err, sql.ErrTxDone) {
				t.Fatalf("lookup failure was lost: %v", err)
			}
		})
	}
}

func TestRemapArchiveAssetReferencesTypedTables(t *testing.T) {
	const assetID int64 = 9007199254740993
	original := dto.TaskArchiveTables{
		ExplorationAnchors: []dto.TaskArchiveExplorationAnchor{{NodeID: assetID, AssetID: assetID}},
		TaskAssetLinks:     []dto.TaskArchiveTaskAssetLink{{TaskID: 42, AssetID: assetID}},
		ExplorationNodes:   []dto.TaskArchiveExplorationNode{{ID: assetID, Payload: json.RawMessage(`{"asset_ids":[9007199254740993,2],"other":9007199254740993}`)}},
		Findings:           []dto.TaskArchiveFinding{{ID: 1, AssetIDs: []int64{assetID, 2}}},
		Tasks:              []dto.TaskArchiveTask{{ID: 42}},
	}
	tables, err := remapArchiveAssetReferences(original, map[int64]int64{assetID: 7})
	require.NoError(t, err)
	require.Equal(t, assetID, tables.ExplorationAnchors[0].NodeID)
	require.Equal(t, int64(7), tables.ExplorationAnchors[0].AssetID)
	require.Equal(t, int64(7), tables.TaskAssetLinks[0].AssetID)
	require.JSONEq(t, `{"asset_ids":[7,2],"other":9007199254740993}`, string(tables.ExplorationNodes[0].Payload))
	require.Equal(t, []int64{7, 2}, tables.Findings[0].AssetIDs)
	require.Equal(t, original.Tasks, tables.Tasks)
	require.Equal(t, assetID, original.ExplorationAnchors[0].AssetID)
	require.Equal(t, []int64{assetID, 2}, original.Findings[0].AssetIDs)
	require.JSONEq(t, `{"asset_ids":[9007199254740993,2],"other":9007199254740993}`, string(original.ExplorationNodes[0].Payload))
}

func TestTaskArchiveReadAtomicSnapshot(t *testing.T) {
	d, _ := initTestDB(t)
	llmStore := NewLLMStoreWithDB(d)
	require.NoError(t, llmStore.EnsureLLMRecordsTable())
	require.NoError(t, llmStore.EnsureLLMUsageTable())
	tasks := NewTaskStoreWithDB(d)
	task, err := tasks.CreateTaskWithOptions("atomic archive", "fixture", TaskCreateOptions{})
	require.NoError(t, err)
	other, err := tasks.CreateTaskWithOptions("other task", "fixture", TaskCreateOptions{})
	require.NoError(t, err)
	assetID, err := NewAssetStoreWithDB(d).UpsertRootDomain(UpsertRootDomainReq{Domain: "snapshot.example", TaskID: task.ID})
	require.NoError(t, err)
	usage := &LLMUsage{TaskID: fmt.Sprint(task.ID), ExplorationID: task.ExplorationID, InputTokens: 10}
	require.NoError(t, llmStore.InsertLLMUsage(usage))
	count := 2*archiveLLMRecordPageSize + 1
	var wantIDs []int64
	for i := 0; i < count; i++ {
		id := int64(101 + i*2)
		wantIDs = append(wantIDs, id)
		_, err = d.BunDB.DB.Exec(`INSERT INTO llm_records(id,task_id,ts,raw_request,raw_response,input_tokens) VALUES($1,$2,NULL,NULL,'',0)`, id, fmt.Sprint(task.ID))
		require.NoError(t, err)
	}
	_, err = d.BunDB.DB.Exec(`INSERT INTO llm_records(id,task_id) VALUES(102,$1)`, fmt.Sprint(other.ID))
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
			require.NoError(t, llmStore.InsertLLMUsage(usage))
			_, err = d.BunDB.DB.Exec(`DELETE FROM llm_records WHERE id=$1`, wantIDs[len(wantIDs)-1])
			require.NoError(t, err)
			_, err = d.BunDB.DB.Exec(`INSERT INTO llm_records(id,task_id) VALUES(9999,$1)`, fmt.Sprint(task.ID))
			require.NoError(t, err)
			_, err = d.BunDB.DB.Exec(`UPDATE assets SET task_ids=array_append(task_ids,$2) WHERE id=$1`, assetID, other.ID)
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
	require.Zero(t, d.BunDB.DB.Stats().InUse, "export must release its connection")
	live, err := NewTaskArchiveStoreWithDB(d).ReadTaskArchive(t.Context(), task.ID, nil)
	require.NoError(t, err)
	require.Equal(t, int64(2), live.TokenStatistics.Totals.Calls)
	require.NotContains(t, live.ExclusiveAssetIDs, assetID)
	require.Len(t, live.Tables.LLMRecords, count)
	require.Equal(t, int64(9999), live.Tables.LLMRecords[count-1].ID)
}

func TestTaskArchiveReadCancellationClosesChannelAndTransaction(t *testing.T) {
	d, _ := initTestDB(t)
	llmStore := NewLLMStoreWithDB(d)
	require.NoError(t, llmStore.EnsureLLMRecordsTable())
	require.NoError(t, llmStore.EnsureLLMUsageTable())
	task, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("cancel archive", "fixture", TaskCreateOptions{})
	require.NoError(t, err)
	for i := 0; i < 3; i++ {
		require.NoError(t, llmStore.InsertLLMRecord(&LLMRecord{TaskID: fmt.Sprint(task.ID)}))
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
	require.Eventually(t, func() bool { return d.BunDB.DB.Stats().InUse == 0 }, time.Second, time.Millisecond)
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

func TestTaskArchiveStatisticsQueries(t *testing.T) {
	d, _ := initTestDB(t)
	ledger := NewUsageStoreWithDB(d)
	llmStore := NewLLMStoreWithDB(d)
	require.NoError(t, llmStore.EnsureLLMUsageTable())
	task, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("archive statistics", "fixture", TaskCreateOptions{})
	require.NoError(t, err)
	reader := &taskArchiveStoreImpl{executor: d.Core}
	tx, err := d.Core.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer tx.Rollback()
	emptyTokens, err := reader.archiveTaskTokenStatistics(t.Context(), tx, task.ID, task.ExplorationID)
	require.NoError(t, err)
	require.Equal(t, TaskArchiveTokenTotals{}, emptyTokens.Totals)
	require.Empty(t, emptyTokens.Profiles)
	require.Empty(t, emptyTokens.Daily)
	for _, found := range []bool{true, false} {
		emptySkills, err := reader.archiveTaskSkillStatistics(t.Context(), tx, task.ID, task.ExplorationID, found)
		require.NoError(t, err)
		require.Empty(t, emptySkills)
	}
	emptyTools, err := reader.archiveTaskToolCounts(t.Context(), tx, task.ID, task.ExplorationID)
	require.NoError(t, err)
	require.Empty(t, emptyTools)
	emptyFindings, err := reader.archiveTaskFindingStatistics(t.Context(), tx, task.ID, task.ExplorationID)
	require.NoError(t, err)
	require.Empty(t, emptyFindings.Counts)
	require.Zero(t, emptyFindings.Summary.Total)
	require.Empty(t, emptyFindings.Summary.VulnClasses)

	for _, usage := range []LLMUsage{
		{TaskID: fmt.Sprint(task.ID), ExplorationID: task.ExplorationID, ProfileName: "profile", InputTokens: 11, OutputTokens: 7, CacheRead: 3, CacheWrite: 2},
		{ExplorationID: task.ExplorationID, ProfileName: "profile", InputTokens: 5, OutputTokens: 4, CacheRead: 2, CacheWrite: 1},
		{TaskID: "unrelated", ExplorationID: task.ExplorationID + 100, ProfileName: "other", InputTokens: 999},
	} {
		require.NoError(t, llmStore.InsertLLMUsage(&usage))
	}
	// A timestamp crossing midnight outside UTC verifies daily bucketing.
	_, err = d.BunDB.DB.Exec(`UPDATE llm_usage SET ts='2026-01-02T01:00:00+08:00'`)
	require.NoError(t, err)
	for _, usage := range []SkillUsage{
		{TaskID: task.ID, ExplorationID: task.ExplorationID, Skill: "known", AgentKey: "worker", Found: true},
		{ExplorationID: task.ExplorationID, Skill: "known", AgentKey: "planner", Found: true},
		{TaskID: task.ID, Skill: "missing", Found: false},
		{TaskID: task.ID + 100, ExplorationID: task.ExplorationID + 100, Skill: "unrelated", Found: true},
	} {
		require.NoError(t, ledger.InsertSkillUsage(&usage))
	}
	for _, usage := range []ToolUsage{
		{TaskID: task.ID, ExplorationID: task.ExplorationID, ToolKey: "tool"},
		{ExplorationID: task.ExplorationID, ToolKey: "tool"},
		{TaskID: task.ID + 100, ExplorationID: task.ExplorationID + 100, ToolKey: "unrelated"},
	} {
		require.NoError(t, ledger.InsertToolUsage(&usage))
	}
	findingStore := NewFindingStoreWithDB(d)
	_, err = findingStore.AddFinding(task.ID, 0, "class", "first", SeverityHigh, "", "", "worker", nil)
	require.NoError(t, err)
	second, err := findingStore.AddFinding(task.ID, 0, "class", "second", SeverityLow, "", "", "worker", nil)
	require.NoError(t, err)
	_, err = d.BunDB.DB.Exec(`UPDATE findings SET status='confirmed' WHERE id=$1`, second)
	require.NoError(t, err)
	_, err = findingStore.AddFinding(0, 0, "unrelated", "outside task", SeverityCritical, "", "", "worker", nil)
	require.NoError(t, err)

	tokens, err := reader.archiveTaskTokenStatistics(t.Context(), tx, task.ID, task.ExplorationID)
	require.NoError(t, err)
	skills, err := reader.archiveTaskSkillStatistics(t.Context(), tx, task.ID, task.ExplorationID, true)
	require.NoError(t, err)
	missingSkills, err := reader.archiveTaskSkillStatistics(t.Context(), tx, task.ID, task.ExplorationID, false)
	require.NoError(t, err)
	tools, err := reader.archiveTaskToolCounts(t.Context(), tx, task.ID, task.ExplorationID)
	require.NoError(t, err)
	findings, err := reader.archiveTaskFindingStatistics(t.Context(), tx, task.ID, task.ExplorationID)
	require.NoError(t, err)
	require.Equal(t, TaskArchiveTokenTotals{Calls: 2, InputTokens: 16, OutputTokens: 11, CacheReadTokens: 5, CacheWriteTokens: 3}, tokens.Totals)
	require.Equal(t, []ProfileUsage{{ProfileName: "profile", Calls: 2, Tasks: 1, InputTokens: 16, OutputTokens: 11, CacheReadTokens: 5, CacheWriteTokens: 3}}, tokens.Profiles)
	require.Equal(t, []ProfileDayUsage{{ProfileName: "profile", Date: "2026-01-01", InputTokens: 16, OutputTokens: 11, CacheReadTokens: 5}}, tokens.Daily)
	require.Len(t, skills, 1)
	require.Equal(t, "known", skills[0].Skill)
	require.Equal(t, 2, skills[0].Calls)
	require.Equal(t, 1, skills[0].Tasks)
	require.ElementsMatch(t, []string{"worker", "planner"}, skills[0].Agents)
	require.NotNil(t, skills[0].LastUsed)
	require.WithinDuration(t, time.Now(), *skills[0].LastUsed, time.Minute)
	require.Len(t, missingSkills, 1)
	require.Equal(t, "missing", missingSkills[0].Skill)
	require.Equal(t, 1, missingSkills[0].Calls)
	require.Zero(t, missingSkills[0].Tasks)
	require.Equal(t, []string{}, missingSkills[0].Agents)
	require.Equal(t, []TaskArchiveCount{{Name: "tool", Count: 2}}, tools)
	require.ElementsMatch(t, []TaskArchiveCount{{Name: "high", Count: 1}, {Name: "low", Count: 1}}, findings.Counts)
	require.Equal(t, FindingStats{Total: 2, Pending: 1, High: 1, Low: 1, VulnClasses: []string{"class"}}, findings.Summary)
}
