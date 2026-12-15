package db

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
)

func TestRegisterTaskAssetScopesCreatesAssetsAndPersistsTextScope(t *testing.T) {
	d, _ := initTestDB(t)
	assetStore := NewAssetStoreWithDB(d)

	task, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("manual scope registration", "goal", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	suffix := time.Now().UnixNano()
	domain := fmt.Sprintf("manual-scope-%d.example.test", suffix)
	ip := fmt.Sprintf("203.0.%d.%d", (suffix/250)%250, suffix%250+1)
	const summary = "manual scope registration"
	inputs := []dto.TaskScope{
		{TaskID: task.ID, Source: "manual", Reason: summary, Kind: "root_domain", Domain: domain},
		{TaskID: task.ID, Source: "manual", Reason: summary, Kind: "ip", Net: ip + "/32"},
		{TaskID: task.ID, Source: "manual", Reason: summary, Kind: "cidr", Net: "198.51.100.0/24"},
		{TaskID: task.ID, Source: "manual", Reason: summary, Kind: "icp", Value: "京icp备12345678号-1"},
		{TaskID: task.ID, Source: "manual", Reason: summary, Kind: "keyword", Value: "acme security"},
	}

	first, err := assetStore.RegisterTaskAssetScopes(inputs)
	if err != nil {
		t.Fatal(err)
	}
	if first.Requested != 5 || first.AssetsLinked != 2 || first.AssetsExisting != 0 || first.ScopesAdded != 5 || first.ScopesExisting != 0 {
		t.Fatalf("unexpected first mutation: %+v", first)
	}
	assets, err := assetStore.QueryByTask(task.ID, "", 10, 0)
	if err != nil || len(assets) != 2 {
		t.Fatalf("task assets=%+v err=%v", assets, err)
	}
	for _, asset := range assets {
		if asset.TaskSource != "manual" || asset.TaskSourceSummary != summary {
			t.Fatalf("unexpected task asset provenance: %+v", asset)
		}
	}
	taskScopeStore := NewTaskScopeStoreWithDB(d)
	scopes, err := taskScopeStore.List(t.Context(), task.ID)
	if err != nil || len(scopes) != 5 {
		t.Fatalf("task scope=%+v err=%v", scopes, err)
	}
	values := map[string]string{}
	for _, scope := range scopes {
		values[scope.Kind] = scope.Value
	}
	if values["icp"] != inputs[3].Value || values["keyword"] != inputs[4].Value {
		t.Fatalf("text scope not normalized: %+v", values)
	}

	second, err := assetStore.RegisterTaskAssetScopes(inputs)
	if err != nil {
		t.Fatal(err)
	}
	if second.AssetsExisting != 2 || second.AssetsLinked != 0 || second.ScopesExisting != 5 || second.ScopesAdded != 0 {
		t.Fatalf("unexpected idempotent mutation: %+v", second)
	}

	rollbackDomain := fmt.Sprintf("rollback-%d.example.test", suffix)
	_, err = assetStore.RegisterTaskAssetScopes([]dto.TaskScope{
		{TaskID: task.ID, Source: "manual", Reason: summary, Kind: "root_domain", Domain: rollbackDomain},
		{TaskID: task.ID, Source: "manual", Reason: summary, Kind: "cidr", Net: "invalid"},
	})
	if err == nil {
		t.Fatal("invalid database CIDR should fail after the first asset write")
	}
	var rollbackAssets int
	if err := d.BunDB.DB.QueryRow(`SELECT count(*) FROM assets WHERE type='root_domain' AND domain=$1`, rollbackDomain).Scan(&rollbackAssets); err != nil {
		t.Fatal(err)
	}
	if rollbackAssets != 0 {
		t.Fatalf("invalid request created %d assets", rollbackAssets)
	}
	remaining, err := taskScopeStore.List(t.Context(), task.ID)
	if err != nil || len(remaining) != len(scopes) {
		t.Fatalf("failed registration changed task scope: %+v err=%v", remaining, err)
	}
}

func TestTaskAssetAttachDetachPreservesGlobalAssetAndAnchors(t *testing.T) {
	d, _ := initTestDB(t)
	assetStore := NewAssetStoreWithDB(d)

	task, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("asset editing", "goal", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	assetID, err := assetStore.UpsertRootDomain(UpsertRootDomainReq{Domain: fmt.Sprintf("manual-%d.example.test", time.Now().UnixNano())})
	if err != nil {
		t.Fatal(err)
	}

	mutation, err := assetStore.AttachAssetsToTask(task.ID, []int64{assetID, assetID}, "授权资产清单第 3 项")
	if err != nil {
		t.Fatal(err)
	}
	if mutation.Requested != 1 || mutation.Attached != 1 || mutation.Existing != 0 {
		t.Fatalf("unexpected first mutation: %+v", mutation)
	}
	assets, err := assetStore.QueryByTask(task.ID, "", 10, 0)
	if err != nil || len(assets) != 1 {
		t.Fatalf("task assets=%+v err=%v", assets, err)
	}
	if assets[0].TaskSource != "manual" || assets[0].TaskSourceSummary != "授权资产清单第 3 项" {
		t.Fatalf("unexpected provenance: %+v", assets[0])
	}

	intentID, err := NewExplorationNodeStoreWithDB(d).AddIntent(task.ExplorationID, map[string]any{"summary": "test asset"}, 5, []int64{assetID}, "human")
	if err != nil {
		t.Fatal(err)
	}
	detached, err := assetStore.DetachAssetFromTask(task.ID, assetID)
	if err != nil || !detached {
		t.Fatalf("detach=%v err=%v", detached, err)
	}
	if assets, err := assetStore.QueryByTask(task.ID, "", 10, 0); err != nil || len(assets) != 0 {
		t.Fatalf("detached task assets=%+v err=%v", assets, err)
	}
	var global, anchors, links int
	_ = d.BunDB.DB.QueryRow(`SELECT count(*) FROM assets WHERE id=$1`, assetID).Scan(&global)
	_ = d.BunDB.DB.QueryRow(`SELECT count(*) FROM exploration_anchors WHERE node_id=$1 AND asset_id=$2`, intentID, assetID).Scan(&anchors)
	_ = d.BunDB.DB.QueryRow(`SELECT count(*) FROM task_asset_links WHERE task_id=$1 AND asset_id=$2`, task.ID, assetID).Scan(&links)
	if global != 1 || anchors != 1 || links != 0 {
		t.Fatalf("global=%d anchors=%d links=%d", global, anchors, links)
	}
}

func TestIntentAssetsIncludesDirectSourceProvenance(t *testing.T) {
	d, _ := initTestDB(t)
	assetStore := NewAssetStoreWithDB(d)

	source, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("source assets", "goal", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	current, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("current assets", "goal", TaskCreateOptions{SourceTaskIDs: []int64{source.ID}})
	if err != nil {
		t.Fatal(err)
	}

	assetID, err := assetStore.UpsertHTTPService(UpsertHTTPServiceReq{
		URL: fmt.Sprintf("https://intent-%d.example.test", time.Now().UnixNano()), TaskID: source.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	nodeStore := NewExplorationNodeStoreWithDB(d)
	intentID, err := nodeStore.AddIntent(source.ExplorationID, map[string]any{"summary": "source worker"}, 5, []int64{assetID}, "planner")
	if err != nil {
		t.Fatal(err)
	}
	if err := nodeStore.SetNodeState(source.ExplorationID, intentID, "done"); err != nil {
		t.Fatal(err)
	}
	nodeID := intentID
	if err := assetStore.SetTaskAssetSource(source.ID, assetID, "agent", "Worker 通过 insert_assets 登记", &nodeID); err != nil {
		t.Fatal(err)
	}

	assets, err := assetStore.IntentAssets(current.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(assets) != 1 || assets[0].IntentID != intentID || assets[0].SourceTaskID != source.ID || !assets[0].Inherited {
		t.Fatalf("unexpected intent assets: %+v", assets)
	}
	if assets[0].Source != "agent" || assets[0].SourceSummary == "" || assets[0].SourceNodeID == nil || *assets[0].SourceNodeID != intentID {
		t.Fatalf("unexpected intent provenance: %+v", assets[0])
	}
}

func TestRegisterTaskAssetScopesRejectsMixedTasksBeforeWrite(t *testing.T) {
	store := &assetStoreImpl{}
	_, err := store.RegisterTaskAssetScopes([]dto.TaskScope{
		{TaskID: 1, Kind: "keyword", Value: "one"},
		{TaskID: 2, Kind: "keyword", Value: "two"},
	})
	if !errors.Is(err, ErrTaskAssetInvalid) {
		t.Fatalf("mixed tasks: got %v, want ErrTaskAssetInvalid", err)
	}
}
