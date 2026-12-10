package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"testing"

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
	if err := NewTaskStoreWithDB(d).SetPaused(dependent.ID, true); err != nil {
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
	if err := NewTaskStoreWithDB(d).SetPaused(task.ID, true); err != nil {
		t.Fatal(err)
	}
	queued, err := NewTaskArchiveStoreWithDB(d).QueueTaskArchive(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE task_archives SET state=$2,phase='snapshot_database',progress=10 WHERE id=$1`, queued.ID, Archiving); err != nil {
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
	tx, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	store := &taskArchiveStoreImpl{db: d}
	referenceID := int64(1)
	for name, restore := range map[string]func() error{
		"task": func() error {
			_, err := store.restoreArchivedTask(tx, &dto.TaskArchiveSnapshot{Tables: dto.TaskArchiveTables{Tasks: []dto.TaskArchiveTask{{ID: 1, CategoryID: &referenceID}}}}, 1, 1, 0)
			return err
		},
		"asset company": func() error {
			_, _, err := store.restoreArchiveAssets(tx, 1, []dto.TaskArchiveAsset{{ID: 1, CompanyID: &referenceID}})
			return err
		},
		"task relation": func() error {
			_, err := store.restoreTaskRelations(tx, 1, []dto.TaskArchiveTaskRelation{{SourceTaskID: 1}})
			return err
		},
		"scope company": func() error {
			_, err := store.restoreTaskScopes(tx, []dto.TaskArchiveTaskScope{{CompanyID: &referenceID}})
			return err
		},
		"LLM profile": func() error {
			_, err := store.restoreTaskLLMProfiles(tx, []dto.TaskArchiveTaskLLMProfile{{ProfileID: 1}})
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
