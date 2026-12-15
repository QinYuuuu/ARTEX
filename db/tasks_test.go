package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
)

func TestTaskStoreUninitialized(t *testing.T) {
	for name, connection := range map[string]*DB{"nil": nil, "empty": {}} {
		t.Run(name, func(t *testing.T) {
			store := NewTaskStoreWithDB(connection)
			checks := map[string]func() error{
				"read": func() error {
					_, err := store.GetTask(1)
					return err
				},
				"list": func() error {
					_, err := store.ListTasks()
					return err
				},
				"metrics": func() error {
					_, err := store.TaskListMetricsAll()
					return err
				},
				"profiles": func() error {
					_, err := store.TaskLLMProfiles(1)
					return err
				},
				"create transaction": func() error {
					_, err := store.CreateTaskWithOptions("fixture", "fixture", TaskCreateOptions{})
					return err
				},
				"pause": func() error {
					_, err := store.ApplyTaskPause(1)
					return err
				},
				"status": func() error {
					_, err := store.SetStatus(1, "running")
					return err
				},
				"terminal": func() error {
					_, _, err := store.SetTerminalStatusGuarded(1, "done")
					return err
				},
				"first run": func() error {
					_, _, err := store.StampFirstRun(1, 60)
					return err
				},
				"admission": func() error {
					_, err := store.ApplyTaskAdmission(1, "running", false, "", false, "pending")
					return err
				},
				"delete transaction": func() error {
					_, err := store.DeleteTaskCascadePrepared(1, true, true, true, func(TaskDeletePreparation) error {
						t.Error("delete preparation ran without a database")
						return nil
					})
					return err
				},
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

func TestTaskLifecycleAndDeleteCascade(t *testing.T) {
	d, _ := initTestDB(t)

	tk, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("迁移测试", "目标X", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// populate the exploration subgraph
	es := NewExplorationNodeStoreWithDB(d)
	if _, err := es.AddIntent(tk.ExplorationID, map[string]any{"summary": "x"}, 5, nil, "planner"); err != nil {
		t.Fatal(err)
	}

	// pause + status
	if _, err := NewTaskStoreWithDB(d).ApplyTaskPause(tk.ID); err != nil {
		t.Fatal(err)
	}
	got, err := NewTaskStoreWithDB(d).GetTask(tk.ID)
	if err != nil || got == nil || !got.Paused {
		t.Fatalf("paused not persisted: %+v err=%v", got, err)
	}
	if got.Queued {
		t.Fatalf("new task should not be queued: %+v", got)
	}

	// queued (concurrency-hold) flag round-trips independently of paused
	if _, _, err := NewTaskStoreWithDB(d).EnqueueTask(tk.ID, "bootstrap"); err != nil {
		t.Fatal(err)
	}
	if g, _ := NewTaskStoreWithDB(d).GetTask(tk.ID); g == nil || !g.Queued {
		t.Fatalf("queued not persisted: %+v", g)
	}
	if _, err := NewTaskStoreWithDB(d).ApplyTaskAdmission(tk.ID, "running", false, "", false, tk.Status); err != nil {
		t.Fatal(err)
	}
	if g, _ := NewTaskStoreWithDB(d).GetTask(tk.ID); g == nil || g.Queued || g.Paused || g.QueuedAt != nil || g.QueueMode != "" {
		t.Fatalf("queued not cleared: %+v", g)
	}

	// list contains it
	list, _ := NewTaskStoreWithDB(d).ListTasks()
	found := false
	for _, x := range list {
		if x.ID == tk.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("task not in list")
	}

	// delete cascades exploration subgraph
	if _, err := NewTaskStoreWithDB(d).DeleteTaskCascadePrepared(tk.ID, false, false, false, nil); err != nil {
		t.Fatal(err)
	}
	if g, _ := NewTaskStoreWithDB(d).GetTask(tk.ID); g != nil {
		t.Fatalf("task should be gone")
	}
	var nodes int
	d.BunDB.DB.QueryRow(`SELECT count(*) FROM exploration_nodes WHERE exploration_id=$1`, tk.ExplorationID).Scan(&nodes)
	if nodes != 0 {
		t.Fatalf("exploration nodes should be cascade-deleted, got %d", nodes)
	}
	var exps int
	d.BunDB.DB.QueryRow(`SELECT count(*) FROM explorations WHERE id=$1`, tk.ExplorationID).Scan(&exps)
	if exps != 0 {
		t.Fatalf("exploration should be deleted, got %d", exps)
	}
}

func TestTaskDeleteCascadeAssets(t *testing.T) {
	d, _ := initTestDB(t)

	first, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("级联删除测试", "目标A", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("共享资产保留测试", "目标B", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	assets := NewAssetStoreWithDB(d)
	exclusiveID, err := assets.UpsertRootDomain(UpsertRootDomainReq{
		Domain: fmt.Sprintf("delete-%d.example.test", first.ID),
		TaskID: first.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	sharedDomain := fmt.Sprintf("shared-%d.example.test", first.ID)
	sharedID, err := assets.UpsertRootDomain(UpsertRootDomainReq{Domain: sharedDomain, TaskID: first.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := assets.UpsertRootDomain(UpsertRootDomainReq{Domain: sharedDomain, TaskID: second.ID}); err != nil {
		t.Fatal(err)
	}
	anchorOnlyDomain := fmt.Sprintf("anchor-only-%d.example.test", first.ID)
	anchorOnlyID, err := assets.UpsertRootDomain(UpsertRootDomainReq{Domain: anchorOnlyDomain})
	if err != nil {
		t.Fatal(err)
	}
	nodeStore := NewExplorationNodeStoreWithDB(d)
	firstOrigin, err := nodeStore.OriginFactID(first.ExplorationID)
	if err != nil || firstOrigin == 0 {
		t.Fatalf("first origin: id=%d err=%v", firstOrigin, err)
	}
	anchorStore := NewExplorationAnchorStoreWithDB(d)
	if err := anchorStore.Anchor(firstOrigin, anchorOnlyID); err != nil {
		t.Fatal(err)
	}
	protectedDomain := fmt.Sprintf("other-anchor-%d.example.test", first.ID)
	protectedID, err := assets.UpsertRootDomain(UpsertRootDomainReq{Domain: protectedDomain, TaskID: first.ID})
	if err != nil {
		t.Fatal(err)
	}
	secondOrigin, err := nodeStore.OriginFactID(second.ExplorationID)
	if err != nil || secondOrigin == 0 {
		t.Fatalf("second origin: id=%d err=%v", secondOrigin, err)
	}
	if err := anchorStore.Anchor(secondOrigin, protectedID); err != nil {
		t.Fatal(err)
	}

	hosts, err := assets.HostsByTask(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	hostSet := make(map[string]bool, len(hosts))
	for _, host := range hosts {
		hostSet[host] = true
	}
	if !hostSet[fmt.Sprintf("delete-%d.example.test", first.ID)] || !hostSet[sharedDomain] {
		t.Fatalf("task hosts missing cascade fixtures: %v", hosts)
	}
	deletableHosts, err := assets.HostsForTaskDeletion(first.ID, first.ExplorationID)
	if err != nil {
		t.Fatal(err)
	}
	deletableSet := make(map[string]bool, len(deletableHosts))
	for _, host := range deletableHosts {
		deletableSet[host] = true
	}
	if !deletableSet[fmt.Sprintf("delete-%d.example.test", first.ID)] || !deletableSet[anchorOnlyDomain] {
		t.Fatalf("exclusive or anchor-only cleanup host missing: %v", deletableHosts)
	}
	if deletableSet[sharedDomain] || deletableSet[protectedDomain] {
		t.Fatalf("shared host was not protected from traffic cleanup: %v", deletableHosts)
	}

	findings := NewFindingStoreWithDB(d)
	findingID, err := findings.AddFinding(first.ID, 0, "__task_delete_cascade__", "", SeverityHigh, "summary", "evidence", "tester", []int64{exclusiveID})
	if err != nil {
		t.Fatal(err)
	}

	result, err := NewTaskStoreWithDB(d).DeleteTaskCascadePrepared(first.ID, true, true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.AssetsDeleted < 2 || result.AssetsDetached < 2 {
		t.Fatalf("unexpected asset cleanup result: %+v", result)
	}
	if result.FindingsDeleted != 1 {
		t.Fatalf("unexpected finding cleanup result: %+v", result)
	}
	if finding, err := findings.GetFinding(findingID); err != nil || finding != nil {
		t.Fatalf("finding should be deleted, got finding=%+v err=%v", finding, err)
	}
	remaining, err := assets.GetByIDs([]int64{exclusiveID, sharedID, anchorOnlyID, protectedID})
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 2 {
		t.Fatalf("only shared and other-anchored assets should remain, got %+v", remaining)
	}
	byID := make(map[int64]*Asset, len(remaining))
	for _, asset := range remaining {
		byID[asset.ID] = asset
	}
	if shared := byID[sharedID]; shared == nil || len(shared.TaskIDs) != 1 || shared.TaskIDs[0] != second.ID {
		t.Fatalf("deleted task should be detached from shared asset: %+v", shared)
	}
	if protected := byID[protectedID]; protected == nil || len(protected.TaskIDs) != 0 {
		t.Fatalf("other task's anchor should preserve the asset after detaching ownership: %+v", protected)
	}
}

func TestTaskRelationsAndLLMFailoverChain(t *testing.T) {
	d, _ := initTestDB(t)
	llmStore := NewLLMStoreWithDB(d)

	suffix := time.Now().UnixNano()
	profileIDs := make([]int64, 0, 3)
	for i := 0; i < 3; i++ {
		id, err := llmStore.SaveProfile(&LLMProfile{
			Name: fmt.Sprintf("task-chain-%d-%d", suffix, i), Format: "openai",
			Model: fmt.Sprintf("model-%d", i), APIKey: "test-key",
		})
		if err != nil {
			t.Fatal(err)
		}
		profileIDs = append(profileIDs, id)
	}

	sourceA, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("source A", "goal A", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	sourceB, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("source B", "goal B", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	child, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("child", "new goal", TaskCreateOptions{
		SourceTaskIDs: []int64{sourceA.ID, sourceB.ID},
		LLMProfileIDs: profileIDs,
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := NewTaskStoreWithDB(d).GetTask(child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(got.SourceTaskIDs) != fmt.Sprint([]int64{sourceA.ID, sourceB.ID}) {
		t.Fatalf("unexpected direct sources: %v", got.SourceTaskIDs)
	}
	if fmt.Sprint(got.LLMProfileIDs) != fmt.Sprint(profileIDs) || got.ActiveLLMProfileID == nil || *got.ActiveLLMProfileID != profileIDs[0] {
		t.Fatalf("unexpected initial chain: %+v", got)
	}
	initialRevision := got.LLMChainRevision
	if err := NewTaskStoreWithDB(d).ReplaceTaskLLMProfiles(child.ID, profileIDs, profileIDs[0]); err != nil {
		t.Fatal(err)
	}
	staleRevision, err := NewTaskStoreWithDB(d).MarkTaskLLMProfileQuotaExhaustedAtRevision(child.ID, profileIDs[0], initialRevision, "late quota from prior generation")
	if err != nil {
		t.Fatal(err)
	}
	if !staleRevision.Stale || staleRevision.Advanced || staleRevision.ChainExhausted {
		t.Fatalf("old chain revision changed replacement chain: %+v", staleRevision)
	}
	got, err = NewTaskStoreWithDB(d).GetTask(child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LLMChainRevision <= initialRevision || got.ActiveLLMProfileID == nil || *got.ActiveLLMProfileID != profileIDs[0] {
		t.Fatalf("replacement revision/cursor not preserved: %+v", got)
	}
	replacementRevision := got.LLMChainRevision
	currentRevision := func() int64 {
		t.Helper()
		snapshot, err := NewTaskStoreWithDB(d).GetTask(child.ID)
		if err != nil {
			t.Fatal(err)
		}
		return snapshot.LLMChainRevision
	}

	transition, err := NewTaskStoreWithDB(d).MarkTaskLLMProfileQuotaExhaustedAtRevision(child.ID, profileIDs[0], replacementRevision, "insufficient_quota")
	if err != nil {
		t.Fatal(err)
	}
	if !transition.Advanced || transition.ChainExhausted || transition.NextProfileID == nil || *transition.NextProfileID != profileIDs[1] {
		t.Fatalf("unexpected first transition: %+v", transition)
	}
	got, err = NewTaskStoreWithDB(d).GetTask(child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LLMChainRevision != replacementRevision+1 {
		t.Fatalf("automatic cursor advance did not increment revision: before=%d after=%d", replacementRevision, got.LLMChainRevision)
	}
	late, err := NewTaskStoreWithDB(d).MarkTaskLLMProfileQuotaExhaustedAtRevision(child.ID, profileIDs[0], replacementRevision, "late duplicate")
	if err != nil {
		t.Fatal(err)
	}
	if !late.Stale || late.Advanced || late.NextProfileID != nil {
		t.Fatalf("late failure must reject the previous revision: %+v", late)
	}
	if _, err := NewTaskStoreWithDB(d).MarkTaskLLMProfileQuotaExhaustedAtRevision(child.ID, profileIDs[1], currentRevision(), "quota_exceeded"); err != nil {
		t.Fatal(err)
	}
	lastRevision := currentRevision()
	last, err := NewTaskStoreWithDB(d).MarkTaskLLMProfileQuotaExhaustedAtRevision(child.ID, profileIDs[2], lastRevision, "余额不足")
	if err != nil {
		t.Fatal(err)
	}
	if !last.Advanced || !last.ChainExhausted || last.NextProfileID != nil {
		t.Fatalf("unexpected exhausted transition: %+v", last)
	}
	duplicateLast, err := NewTaskStoreWithDB(d).MarkTaskLLMProfileQuotaExhaustedAtRevision(child.ID, profileIDs[2], lastRevision, "late final duplicate")
	if err != nil {
		t.Fatal(err)
	}
	if !duplicateLast.Stale || duplicateLast.Advanced || duplicateLast.NextProfileID != nil {
		t.Fatalf("duplicate final failure must be idempotent: %+v", duplicateLast)
	}
	got, err = NewTaskStoreWithDB(d).GetTask(child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveLLMProfileID != nil || got.LLMFailoverState != "chain_exhausted" {
		t.Fatalf("chain exhaustion was not persisted: %+v", got)
	}

	// Two requests can observe the same last active profile. Only the transaction
	// that clears the cursor may report an advance; the late one is stale.
	if err := NewTaskStoreWithDB(d).ReplaceTaskLLMProfiles(child.ID, []int64{profileIDs[2]}, profileIDs[2]); err != nil {
		t.Fatal(err)
	}
	transitions := make(chan TaskLLMTransition, 2)
	errs := make(chan error, 2)
	concurrentRevision := currentRevision()
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			transition, markErr := NewTaskStoreWithDB(d).MarkTaskLLMProfileQuotaExhaustedAtRevision(child.ID, profileIDs[2], concurrentRevision, "concurrent final quota")
			if markErr != nil {
				errs <- markErr
				return
			}
			transitions <- transition
		}()
	}
	wg.Wait()
	close(errs)
	close(transitions)
	for markErr := range errs {
		t.Fatal(markErr)
	}
	advanced := 0
	staleCount := 0
	for transition := range transitions {
		if transition.Stale {
			staleCount++
			if transition.Advanced || transition.NextProfileID != nil {
				t.Fatalf("stale concurrent failure changed the cursor: %+v", transition)
			}
			continue
		}
		if transition.Advanced {
			advanced++
		}
		if !transition.ChainExhausted {
			t.Fatalf("concurrent final transition must report exhausted chain: %+v", transition)
		}
	}
	if advanced != 1 || staleCount != 1 {
		t.Fatalf("last profile advanced=%d stale=%d, want one of each", advanced, staleCount)
	}

	// Starting manually from the middle consumes only candidates after that cursor.
	// Earlier ready profiles must not be revived by hydration or unrelated deletes.
	if err := NewTaskStoreWithDB(d).ReplaceTaskLLMProfiles(child.ID, []int64{profileIDs[2], profileIDs[0], profileIDs[1]}, profileIDs[0]); err != nil {
		t.Fatal(err)
	}
	if step, err := NewTaskStoreWithDB(d).MarkTaskLLMProfileQuotaExhaustedAtRevision(child.ID, profileIDs[0], currentRevision(), "middle quota"); err != nil || step.NextProfileID == nil || *step.NextProfileID != profileIDs[1] {
		t.Fatalf("middle cursor did not advance to its successor: transition=%+v err=%v", step, err)
	}
	if end, err := NewTaskStoreWithDB(d).MarkTaskLLMProfileQuotaExhaustedAtRevision(child.ID, profileIDs[1], currentRevision(), "tail quota"); err != nil || !end.ChainExhausted {
		t.Fatalf("tail did not exhaust manual chain: transition=%+v err=%v", end, err)
	}
	got, err = NewTaskStoreWithDB(d).GetTask(child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveLLMProfileID != nil || got.LLMFailoverState != "chain_exhausted" {
		t.Fatalf("hydration revived a profile before the manual cursor: %+v", got)
	}
	unrelatedID, err := llmStore.SaveProfile(&LLMProfile{
		Name: fmt.Sprintf("task-chain-unrelated-%d", suffix), Format: "openai", Model: "other", APIKey: "test-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := llmStore.DeleteProfileContext(t.Context(), unrelatedID); err != nil {
		t.Fatal(err)
	}
	got, err = NewTaskStoreWithDB(d).GetTask(child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveLLMProfileID != nil || got.LLMFailoverState != "chain_exhausted" {
		t.Fatalf("deleting an unrelated profile revived an exhausted chain: %+v", got)
	}

	// A call that finishes after its profile was removed from the chain is stale:
	// preserve the new cursor and surface the original provider error upstream.
	removedProfileRevision := currentRevision()
	if err := NewTaskStoreWithDB(d).ReplaceTaskLLMProfiles(child.ID, []int64{profileIDs[2], profileIDs[1]}, profileIDs[2]); err != nil {
		t.Fatal(err)
	}
	stale, err := NewTaskStoreWithDB(d).MarkTaskLLMProfileQuotaExhaustedAtRevision(child.ID, profileIDs[0], removedProfileRevision, "obsolete in-flight quota")
	if err != nil {
		t.Fatalf("removed in-flight profile returned an internal error: %v", err)
	}
	if !stale.Stale || stale.Advanced || stale.ChainExhausted || stale.NextProfileID != nil {
		t.Fatalf("removed in-flight profile changed the replacement chain: %+v", stale)
	}
	got, err = NewTaskStoreWithDB(d).GetTask(child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveLLMProfileID == nil || *got.ActiveLLMProfileID != profileIDs[2] {
		t.Fatalf("stale failure changed active replacement profile: %+v", got)
	}

	if err := NewTaskStoreWithDB(d).ReplaceTaskLLMProfiles(child.ID, []int64{profileIDs[2], profileIDs[0], profileIDs[1]}, profileIDs[0]); err != nil {
		t.Fatal(err)
	}
	got, err = NewTaskStoreWithDB(d).GetTask(child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveLLMProfileID == nil || *got.ActiveLLMProfileID != profileIDs[0] || got.LLMFailoverState != "ready" || got.LLMFailoverReason != "" {
		t.Fatalf("chain reset did not clear failure state: %+v", got)
	}

	if err := llmStore.DeleteProfileContext(t.Context(), profileIDs[0]); err != nil {
		t.Fatal(err)
	}
	got, err = NewTaskStoreWithDB(d).GetTask(child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveLLMProfileID == nil || *got.ActiveLLMProfileID != profileIDs[1] {
		t.Fatalf("deleting active profile did not select next ready entry: %+v", got)
	}
	if err := llmStore.DeleteProfileContext(t.Context(), profileIDs[1]); err != nil {
		t.Fatal(err)
	}
	got, err = NewTaskStoreWithDB(d).GetTask(child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveLLMProfileID != nil || len(got.LLMProfileIDs) != 0 || got.LLMFailoverState != "default" {
		t.Fatalf("deleting active chain tail must fall back instead of wrapping: %+v", got)
	}

	if _, err := NewTaskStoreWithDB(d).DeleteTaskCascadePrepared(sourceA.ID, false, false, false, nil); err != nil {
		t.Fatal(err)
	}
	got, err = NewTaskStoreWithDB(d).GetTask(child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(got.SourceTaskIDs) != fmt.Sprint([]int64{sourceB.ID}) {
		t.Fatalf("source delete did not cascade only its relation: %v", got.SourceTaskIDs)
	}
}

func TestTaskContextRejectsDuplicatesAndAllowsTerminalLLMEdits(t *testing.T) {
	d, _ := initTestDB(t)

	source, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("source", "goal", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("bad", "goal", TaskCreateOptions{SourceTaskIDs: []int64{source.ID, source.ID}}); err == nil {
		t.Fatal("duplicate source task ids should be rejected")
	}

	// 终态任务仍然可以改 LLM 配置链:任务结束后主 Agent 对话继续走这条链,
	// 链上模型不可用时必须还能换。
	profileID, err := NewLLMStoreWithDB(d).SaveProfile(&LLMProfile{
		Name: fmt.Sprintf("terminal-chain-%d", time.Now().UnixNano()), Format: "openai",
		Model: "terminal-model", APIKey: "test-key",
	})
	if err != nil {
		t.Fatal(err)
	}

	task, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("terminal", "goal", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewTaskStoreWithDB(d).SetStatus(task.ID, "done"); err != nil {
		t.Fatal(err)
	}
	if err := NewTaskStoreWithDB(d).ReplaceTaskLLMProfiles(task.ID, []int64{profileID}, profileID); err != nil {
		t.Fatalf("terminal task LLM edit should be allowed: %v", err)
	}
	got, err := NewTaskStoreWithDB(d).GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(got.LLMProfileIDs) != fmt.Sprint([]int64{profileID}) {
		t.Fatalf("terminal task chain not persisted: %v", got.LLMProfileIDs)
	}
	if got.ActiveLLMProfileID == nil || *got.ActiveLLMProfileID != profileID {
		t.Fatalf("terminal task active profile not persisted: %v", got.ActiveLLMProfileID)
	}
	if err := NewTaskStoreWithDB(d).ReplaceTaskLLMProfiles(task.ID, nil, 0); err != nil {
		t.Fatalf("clearing a terminal task's chain should be allowed: %v", err)
	}
}

func TestCreateTaskWithCompanyScopes(t *testing.T) {
	d, _ := initTestDB(t)
	companies := NewCompanyStoreWithDB(d)

	suffix := time.Now().UnixNano()
	companyA, _, err := companies.UpsertCompany(fmt.Sprintf("Task Company A %d", suffix), "")
	if err != nil {
		t.Fatal(err)
	}
	companyB, _, err := companies.UpsertCompany(fmt.Sprintf("Task Company B %d", suffix), "")
	if err != nil {
		t.Fatal(err)
	}
	emptyCompany, _, err := companies.UpsertCompany(fmt.Sprintf("Task Empty Company %d", suffix), "")
	if err != nil {
		t.Fatal(err)
	}

	existingTask, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("existing company asset owner", "goal", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var companyAssetA, companyAssetB int64
	domainA := fmt.Sprintf("task-company-a-%d.example.test", suffix)
	domainB := fmt.Sprintf("task-company-b-%d.example.test", suffix)
	if err := d.BunDB.DB.QueryRow(`
INSERT INTO assets(type, domain, root_domain, company_id, company_source, task_ids)
VALUES ('root_domain',$1,$1,$2,'explicit',ARRAY[$3]::bigint[])
RETURNING id`, domainA, companyA, existingTask.ID).Scan(&companyAssetA); err != nil {
		t.Fatal(err)
	}
	if err := d.BunDB.DB.QueryRow(`
INSERT INTO assets(type, domain, root_domain, company_id, company_source)
VALUES ('root_domain',$1,$1,$2,'explicit')
RETURNING id`, domainB, companyB).Scan(&companyAssetB); err != nil {
		t.Fatal(err)
	}

	task, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("company-scoped task", "use company scope", TaskCreateOptions{
		CompanyIDs: []int64{companyA, companyB},
	})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(task.CompanyIDs) != fmt.Sprint([]int64{companyA, companyB}) {
		t.Fatalf("creation result company IDs=%v", task.CompanyIDs)
	}
	got, err := NewTaskStoreWithDB(d).GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(got.CompanyIDs) != fmt.Sprint([]int64{companyA, companyB}) {
		t.Fatalf("hydrated company IDs=%v", got.CompanyIDs)
	}
	var scopeCount int
	if err := d.BunDB.DB.QueryRow(`SELECT count(*) FROM task_scope WHERE task_id=$1 AND kind='company'`, task.ID).Scan(&scopeCount); err != nil {
		t.Fatal(err)
	}
	if scopeCount != 2 {
		t.Fatalf("company task scope rows=%d want 2", scopeCount)
	}
	assets, err := NewAssetStoreWithDB(d).QueryByTask(task.ID, "root_domain", 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(assets) != 2 {
		t.Fatalf("company task assets=%d want 2: %+v", len(assets), assets)
	}
	assetByID := make(map[int64]*Asset, len(assets))
	for _, asset := range assets {
		assetByID[asset.ID] = asset
	}
	for assetID, companyName := range map[int64]string{
		companyAssetA: fmt.Sprintf("Task Company A %d", suffix),
		companyAssetB: fmt.Sprintf("Task Company B %d", suffix),
	} {
		asset := assetByID[assetID]
		if asset == nil {
			t.Errorf("company asset %d missing from task", assetID)
			continue
		}
		if asset.TaskSource != taskCompanyAssetSource || asset.TaskSourceSummary != "任务创建时关联企业："+companyName {
			t.Errorf("asset %d provenance=%q/%q", assetID, asset.TaskSource, asset.TaskSourceSummary)
		}
	}
	var existingAssociation bool
	if err := d.BunDB.DB.QueryRow(`SELECT $1=ANY(task_ids) FROM assets WHERE id=$2`, existingTask.ID, companyAssetA).Scan(&existingAssociation); err != nil {
		t.Fatal(err)
	}
	if !existingAssociation {
		t.Fatal("company snapshot removed the asset's existing task association")
	}
	var existingSource string
	if err := d.BunDB.DB.QueryRow(`SELECT source FROM task_asset_links WHERE task_id=$1 AND asset_id=$2`, existingTask.ID, companyAssetA).Scan(&existingSource); err != nil {
		t.Fatal(err)
	}
	if existingSource == taskCompanyAssetSource {
		t.Fatalf("company snapshot overwrote another task's provenance: %q", existingSource)
	}

	emptyTask, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("empty company scope", "no current assets", TaskCreateOptions{
		CompanyIDs: []int64{emptyCompany},
	})
	if err != nil {
		t.Fatal(err)
	}
	if assets, err := NewAssetStoreWithDB(d).QueryByTask(emptyTask.ID, "", 10, 0); err != nil || len(assets) != 0 {
		t.Fatalf("empty company task assets=%+v err=%v", assets, err)
	}
	if _, err := NewTaskStoreWithDB(d).DeleteTaskCascadePrepared(emptyTask.ID, false, false, false, nil); err != nil {
		t.Fatal(err)
	}

	duplicateTask, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("duplicate company scope", "deduplicate", TaskCreateOptions{
		CompanyIDs: []int64{companyA, companyA, companyB, companyA},
	})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(duplicateTask.CompanyIDs) != fmt.Sprint([]int64{companyA, companyB}) {
		t.Fatalf("company IDs were not normalized: %v", duplicateTask.CompanyIDs)
	}
	if _, err := NewTaskStoreWithDB(d).DeleteTaskCascadePrepared(duplicateTask.ID, false, false, false, nil); err != nil {
		t.Fatal(err)
	}

	badDescription := fmt.Sprintf("invalid-company-%d", suffix)
	if _, err := NewTaskStoreWithDB(d).CreateTaskWithOptions(badDescription, "rollback", TaskCreateOptions{CompanyIDs: []int64{companyA, 1 << 62}}); !errors.Is(err, ErrTaskCompanyNotFound) {
		t.Fatalf("missing company error=%v, want %v", err, ErrTaskCompanyNotFound)
	}
	var leaked int
	if err := d.BunDB.DB.QueryRow(`SELECT count(*) FROM explorations WHERE description=$1`, badDescription).Scan(&leaked); err != nil {
		t.Fatal(err)
	}
	if leaked != 0 {
		t.Fatalf("failed company association leaked %d exploration rows", leaked)
	}
}

func TestCreateTaskRejectsTooManySourcesBeforeOpeningTransaction(t *testing.T) {
	sourceIDs := make([]int64, MaxTaskSourceCount+1)
	for i := range sourceIDs {
		sourceIDs[i] = int64(i + 1)
	}

	// No database handle is needed: validation must run before Begin so an
	// oversized request cannot consume a connection or create partial rows.
	_, err := NewTaskStoreWithDB(&DB{}).CreateTaskWithOptions("child", "goal", TaskCreateOptions{SourceTaskIDs: sourceIDs})
	if err == nil || !strings.Contains(err.Error(), "too many source tasks") {
		t.Fatalf("expected source-count validation error, got %v", err)
	}
}

func TestNormalizeTaskCompanyIDs(t *testing.T) {
	got, err := NormalizeTaskCompanyIDs([]int64{4, 2, 4, 7, 2})
	if err != nil {
		t.Fatal(err)
	}
	if want := []int64{4, 2, 7}; !reflect.DeepEqual(got, want) {
		t.Fatalf("NormalizeTaskCompanyIDs=%v, want %v", got, want)
	}
	if _, err := NormalizeTaskCompanyIDs([]int64{1, 0}); !errors.Is(err, ErrTaskCompanyIDsInvalid) {
		t.Fatalf("invalid company id error=%v", err)
	}
}

func TestCreateTaskRejectsTooManyCompaniesBeforeOpeningTransaction(t *testing.T) {
	companyIDs := make([]int64, MaxTaskCompanyCount+1)
	for i := range companyIDs {
		companyIDs[i] = int64(i + 1)
	}

	_, err := NewTaskStoreWithDB(&DB{}).CreateTaskWithOptions("child", "goal", TaskCreateOptions{CompanyIDs: companyIDs})
	if !errors.Is(err, ErrTaskCompanyIDsInvalid) {
		t.Fatalf("expected company-count validation error, got %v", err)
	}
}

func TestDeleteTaskTrafficHostsUseOneLockedTransaction(t *testing.T) {
	d, dsn := initTestDB(t)

	t.Run("sharing committed before deletion lock is observed", func(t *testing.T) {
		first, second, host, rootAssetID := createTaskDeleteRaceFixture(t, d)
		serviceURL := "https://" + host + "/concurrent-owner"
		t.Cleanup(func() {
			_, _ = NewTaskStoreWithDB(d).DeleteTaskCascadePrepared(first.ID, false, false, false, nil)
			_, _ = NewTaskStoreWithDB(d).DeleteTaskCascadePrepared(second.ID, false, false, false, nil)
			_, _ = d.BunDB.DB.Exec(`DELETE FROM assets WHERE id=$1 OR url=$2`, rootAssetID, serviceURL)
		})

		writer, _ := openSingleConnectionTestDB(t, dsn)
		writerTx, err := writer.BunDB.DB.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer writerTx.Rollback()
		if _, err := writerTx.Exec(`
INSERT INTO assets(type, url, service_type, domain, task_ids)
VALUES ('service', $1, 'http', $2, ARRAY[$3]::bigint[])`, serviceURL, host, second.ID); err != nil {
			t.Fatal(err)
		}

		deleter, deleterPID := openSingleConnectionTestDB(t, dsn)
		var preparedHosts []string
		deleteDone := make(chan error, 1)
		go func() {
			_, deleteErr := NewTaskStoreWithDB(deleter).DeleteTaskCascadePrepared(first.ID, true, false, false, func(p TaskDeletePreparation) error {
				preparedHosts = append([]string(nil), p.TrafficHosts...)
				return nil
			})
			deleteDone <- deleteErr
		}()

		if err := waitForBackendBlock(d, deleterPID, deleteDone); err != nil {
			t.Fatal(err)
		}
		if err := writerTx.Commit(); err != nil {
			t.Fatal(err)
		}
		if err := waitForOperationResult(deleteDone); err != nil {
			t.Fatal(err)
		}
		if slices.Contains(preparedHosts, host) {
			t.Fatalf("newly shared host %q was selected for traffic deletion: %v", host, preparedHosts)
		}
		var remaining int
		if err := d.BunDB.DB.QueryRow(`SELECT count(*) FROM assets WHERE url=$1 AND $2=ANY(task_ids)`, serviceURL, second.ID).Scan(&remaining); err != nil {
			t.Fatal(err)
		}
		if remaining != 1 {
			t.Fatalf("concurrent owner's asset was not preserved: count=%d", remaining)
		}
	})

	t.Run("sharing cannot enter between host resolution and commit", func(t *testing.T) {
		first, second, host, rootAssetID := createTaskDeleteRaceFixture(t, d)
		serviceURL := "https://" + host + "/late-owner"
		t.Cleanup(func() {
			_, _ = NewTaskStoreWithDB(d).DeleteTaskCascadePrepared(first.ID, false, false, false, nil)
			_, _ = NewTaskStoreWithDB(d).DeleteTaskCascadePrepared(second.ID, false, false, false, nil)
			_, _ = d.BunDB.DB.Exec(`DELETE FROM assets WHERE id=$1 OR url=$2`, rootAssetID, serviceURL)
		})

		deleter, _ := openSingleConnectionTestDB(t, dsn)
		prepared := make(chan TaskDeletePreparation, 1)
		releasePrepare := make(chan struct{})
		deleteDone := make(chan error, 1)
		go func() {
			_, deleteErr := NewTaskStoreWithDB(deleter).DeleteTaskCascadePrepared(first.ID, true, false, false, func(p TaskDeletePreparation) error {
				prepared <- p
				<-releasePrepare
				return nil
			})
			deleteDone <- deleteErr
		}()

		var plan TaskDeletePreparation
		select {
		case plan = <-prepared:
		case err := <-deleteDone:
			close(releasePrepare)
			t.Fatalf("delete returned before preparation: %v", err)
		case <-time.After(5 * time.Second):
			close(releasePrepare)
			t.Fatal("timed out waiting for task delete preparation")
		}
		if !slices.Contains(plan.TrafficHosts, host) {
			close(releasePrepare)
			t.Fatalf("exclusive host %q missing from preparation: %v", host, plan.TrafficHosts)
		}

		writer, writerPID := openSingleConnectionTestDB(t, dsn)
		writerDone := make(chan error, 1)
		go func() {
			_, writeErr := writer.BunDB.DB.Exec(`
INSERT INTO assets(type, url, service_type, domain, task_ids)
VALUES ('service', $1, 'http', $2, ARRAY[$3]::bigint[])`, serviceURL, host, second.ID)
			writerDone <- writeErr
		}()
		if err := waitForBackendBlock(d, writerPID, writerDone); err != nil {
			close(releasePrepare)
			t.Fatal(err)
		}

		close(releasePrepare)
		if err := waitForOperationResult(deleteDone); err != nil {
			t.Fatal(err)
		}
		if err := waitForOperationResult(writerDone); err != nil {
			t.Fatal(err)
		}
	})
}

func createTaskDeleteRaceFixture(t *testing.T, d *DB) (first, second *Task, host string, rootAssetID int64) {
	t.Helper()
	var err error
	first, err = NewTaskStoreWithDB(d).CreateTaskWithOptions("delete race owner", "delete safely", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	second, err = NewTaskStoreWithDB(d).CreateTaskWithOptions("delete race sharer", "preserve shared host", TaskCreateOptions{})
	if err != nil {
		_, _ = NewTaskStoreWithDB(d).DeleteTaskCascadePrepared(first.ID, false, false, false, nil)
		t.Fatal(err)
	}
	host = fmt.Sprintf("task-delete-race-%d.example.test", first.ID)
	rootAssetID, err = NewAssetStoreWithDB(d).UpsertRootDomain(UpsertRootDomainReq{Domain: host, TaskID: first.ID})
	if err != nil {
		_, _ = NewTaskStoreWithDB(d).DeleteTaskCascadePrepared(first.ID, false, false, false, nil)
		_, _ = NewTaskStoreWithDB(d).DeleteTaskCascadePrepared(second.ID, false, false, false, nil)
		t.Fatal(err)
	}
	return first, second, host, rootAssetID
}

type taskQueryCounter struct{ count int }

func (c *taskQueryCounter) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context {
	return ctx
}

func (c *taskQueryCounter) AfterQuery(context.Context, *bun.QueryEvent) { c.count++ }

func TestTaskBunQueries(t *testing.T) {
	d, _ := initTestDB(t)
	// Task operations must work through Bun alone, without the SQL compatibility handle.
	writes := NewTaskStoreWithDB(&DB{Operator: d.Operator})
	reads := writes
	counter := new(taskQueryCounter)
	d.BunDB.AddQueryHook(counter)

	empty, err := reads.ListTasks()
	require.NoError(t, err)
	require.Empty(t, empty)
	missing, err := reads.GetTask(1)
	require.NoError(t, err)
	require.Nil(t, missing)

	first, err := writes.CreateTaskWithOptions("first", "source goal", TaskCreateOptions{})
	require.NoError(t, err)
	second, err := writes.CreateTaskWithOptions("second", "source goal", TaskCreateOptions{})
	require.NoError(t, err)
	category, err := NewTaskCategoryStoreWithDB(d).Create(t.Context(), "query category")
	require.NoError(t, err)
	companyID, _, err := NewCompanyStoreWithDB(d).UpsertCompany("query company", "")
	require.NoError(t, err)
	var profileIDs []int64
	for _, name := range []string{"query profile one", "query profile two"} {
		id, err := NewLLMStoreWithDB(d).SaveProfile(&LLMProfile{
			Name: name, Format: "openai", Model: "test", APIKey: "test-key",
		})
		require.NoError(t, err)
		profileIDs = append(profileIDs, id)
	}
	coverage := false
	task, err := writes.CreateTaskWithOptions("query description", "query goal", TaskCreateOptions{
		Name: "query task", CategoryID: &category.ID,
		SourceTaskIDs: []int64{second.ID, first.ID}, CompanyIDs: []int64{companyID},
		LLMProfileIDs: profileIDs, TimeoutSeconds: 120,
		PlanHeartbeatSeconds: 900, CoverageEnabled: &coverage,
	})
	require.NoError(t, err)
	require.NoError(t, writes.SetParentRef(task.ID, "parent"))
	_, err = writes.ApplyTaskPause(task.ID)
	require.NoError(t, err)
	_, _, err = writes.EnqueueTask(task.ID, "resume")
	require.NoError(t, err)
	firstRun, deadline, err := writes.StampFirstRun(task.ID, 120)
	require.NoError(t, err)
	require.NotNil(t, deadline)
	pinned := true
	_, err = writes.UpdateTask(task.ID, TaskPatch{Pinned: &pinned})
	require.NoError(t, err)
	completion, err := writes.SetStatus(task.ID, "done")
	require.NoError(t, err)

	counter.count = 0
	got, err := reads.GetTask(task.ID)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, 4, counter.count)
	require.Equal(t, task.ID, got.ID)
	require.Equal(t, task.Name, got.Name)
	require.Equal(t, task.Description, got.Description)
	require.Equal(t, task.Goal, got.Goal)
	require.Equal(t, task.ExplorationID, got.ExplorationID)
	require.Equal(t, &category.ID, got.CategoryID)
	require.Equal(t, category.Name, got.CategoryName)
	require.True(t, got.Pinned)
	require.NotNil(t, got.PinnedAt)
	require.True(t, got.Paused)
	require.True(t, got.Queued)
	require.NotNil(t, got.QueuedAt)
	require.Equal(t, "resume", got.QueueMode)
	require.Equal(t, "done", got.Status)
	require.NotNil(t, got.CompletedAt)
	require.Equal(t, got.CompletedAt, completion)
	require.Equal(t, task.CreatedAt, got.CreatedAt)
	require.Equal(t, "parent", got.ParentRef)
	require.Equal(t, 120, got.TimeoutSeconds)
	require.Equal(t, 900, got.PlanHeartbeatSeconds)
	require.False(t, got.CoverageEnabled)
	require.Equal(t, deadline, got.DeadlineAt)
	require.NotNil(t, got.FirstRunAt)
	require.Equal(t, *got.FirstRunAt, firstRun)
	require.Equal(t, 120*time.Second, got.DeadlineAt.Sub(*got.FirstRunAt))
	require.Equal(t, profileIDs, got.LLMProfileIDs)
	require.Equal(t, &profileIDs[0], got.LLMProfileID)
	require.Equal(t, &profileIDs[0], got.ActiveLLMProfileID)
	require.Equal(t, "ready", got.LLMFailoverState)
	require.Equal(t, []int64{companyID}, got.CompanyIDs)
	// Relations created in one transaction share a timestamp; ID breaks ties.
	require.Equal(t, []int64{first.ID, second.ID}, got.SourceTaskIDs)

	counter.count = 0
	listed, err := reads.ListTasks()
	require.NoError(t, err)
	require.Equal(t, 4, counter.count, "list context must use bulk queries")
	require.Len(t, listed, 3)
	require.Equal(t, got, listed[0])
	require.Equal(t, second.ID, listed[1].ID)
	require.Equal(t, first.ID, listed[2].ID)
	require.Equal(t, "", listed[1].CategoryName)
	require.Equal(t, "", listed[1].ParentRef)
	require.False(t, listed[1].Pinned)
	require.Nil(t, listed[1].PinnedAt)
	require.Nil(t, listed[1].FirstRunAt)
	require.Nil(t, listed[1].DeadlineAt)
	require.Nil(t, listed[1].CompletedAt)
	require.True(t, listed[1].CoverageEnabled)
	require.Equal(t, "default", listed[1].LLMFailoverState)
	require.Nil(t, listed[1].ActiveLLMProfileID)
	require.Empty(t, listed[1].LLMProfileIDs)
	defaultTask, err := reads.GetTask(second.ID)
	require.NoError(t, err)
	require.Equal(t, listed[1], defaultTask)

	chain, err := reads.TaskLLMProfiles(task.ID)
	require.NoError(t, err)
	require.Len(t, chain, 2)
	for i, entry := range chain {
		require.Equal(t, profileIDs[i], entry.ProfileID)
		require.Equal(t, i, entry.Position)
		require.Equal(t, "ready", entry.Status)
		require.Empty(t, entry.LastError)
		require.Nil(t, entry.ExhaustedAt)
	}

	// Rejecting the active profile after replacing rows must restore the old chain.
	err = writes.ReplaceTaskLLMProfiles(task.ID, []int64{profileIDs[1]}, profileIDs[0])
	require.ErrorContains(t, err, "is not in the task chain")
	restoredChain, err := reads.TaskLLMProfiles(task.ID)
	require.NoError(t, err)
	require.Equal(t, chain, restoredChain)
	restoredTask, err := reads.GetTask(task.ID)
	require.NoError(t, err)
	require.Equal(t, got, restoredTask)

	// Exhausting a chain started in the middle must not revive earlier entries.
	require.NoError(t, writes.ReplaceTaskLLMProfiles(task.ID, profileIDs, profileIDs[1]))
	got, err = reads.GetTask(task.ID)
	require.NoError(t, err)
	_, err = writes.MarkTaskLLMProfileQuotaExhaustedAtRevision(task.ID, profileIDs[1], got.LLMChainRevision, "quota reached")
	require.NoError(t, err)
	got, err = reads.GetTask(task.ID)
	require.NoError(t, err)
	require.Equal(t, int64(2), got.LLMChainRevision)
	require.Nil(t, got.LLMProfileID)
	require.Nil(t, got.ActiveLLMProfileID)
	require.Equal(t, "chain_exhausted", got.LLMFailoverState)
	require.Equal(t, "quota reached", got.LLMFailoverReason)
	listed, err = reads.ListTasks()
	require.NoError(t, err)
	require.Equal(t, got, listed[0])
	chain, err = reads.TaskLLMProfiles(task.ID)
	require.NoError(t, err)
	require.Equal(t, "quota_exhausted", chain[1].Status)
	require.Equal(t, "quota reached", chain[1].LastError)
	require.NotNil(t, chain[1].ExhaustedAt)

	// Multiple pins sort by pin time before the descending task IDs.
	_, err = writes.UpdateTask(first.ID, TaskPatch{Pinned: &pinned})
	require.NoError(t, err)
	_, err = d.BunDB.DB.Exec("UPDATE tasks SET pinned_at=$1 WHERE id=$2", got.PinnedAt.Add(time.Second), first.ID)
	require.NoError(t, err)
	listed, err = reads.ListTasks()
	require.NoError(t, err)
	require.Equal(t, first.ID, listed[0].ID)
	require.Equal(t, task.ID, listed[1].ID)

	_, err = d.BunDB.DB.Exec("UPDATE tasks SET deleted_at=now() WHERE id=$1", first.ID)
	require.NoError(t, err)
	missing, err = reads.GetTask(first.ID)
	require.NoError(t, err)
	require.Nil(t, missing)
	listed, err = reads.ListTasks()
	require.NoError(t, err)
	require.Len(t, listed, 2)
	require.Equal(t, task.ID, listed[0].ID)
	require.Equal(t, second.ID, listed[1].ID)
}

func TestTaskBunMetadataAndLifecycle(t *testing.T) {
	d, _ := initTestDB(t)
	llmStore := NewLLMStoreWithDB(d)
	require.NoError(t, llmStore.EnsureLLMRecordsTable())
	store := NewTaskStoreWithDB(&DB{Operator: d.Operator})
	category, err := NewTaskCategoryStoreWithDB(d).Create(t.Context(), "metadata")
	require.NoError(t, err)
	task, err := store.CreateTaskWithOptions("description", "goal", TaskCreateOptions{CategoryID: &category.ID})
	require.NoError(t, err)
	name, pinned := "a 'quoted' task", true
	updated, err := store.UpdateTask(task.ID, TaskPatch{Name: &name, Pinned: &pinned})
	require.NoError(t, err)
	require.Equal(t, name, updated.Name)
	require.Equal(t, category.Name, updated.CategoryName)
	require.True(t, updated.Pinned)
	require.NotNil(t, updated.PinnedAt)
	again, err := store.UpdateTask(task.ID, TaskPatch{Pinned: &pinned})
	require.NoError(t, err)
	require.Equal(t, updated, again, "re-pinning preserves the original timestamp")
	again, err = store.UpdateTask(task.ID, TaskPatch{})
	require.NoError(t, err)
	require.Equal(t, updated, again, "an empty patch preserves task fields")
	name = "renamed pinned task"
	again, err = store.UpdateTask(task.ID, TaskPatch{Name: &name, Pinned: &pinned})
	require.NoError(t, err)
	require.Equal(t, name, again.Name)
	require.Equal(t, updated.PinnedAt, again.PinnedAt, "renaming a pinned task preserves its pin time")
	pinned = false
	updated, err = store.UpdateTask(task.ID, TaskPatch{Pinned: &pinned})
	require.NoError(t, err)
	require.False(t, updated.Pinned)
	require.Nil(t, updated.PinnedAt)
	require.Equal(t, name, updated.Name)
	missing, err := store.UpdateTask(-1, TaskPatch{Name: &name})
	require.NoError(t, err)
	require.Nil(t, missing)

	state, err := store.ApplyTaskAdmission(task.ID, "running", true, "bootstrap", false, "created")
	require.NoError(t, err)
	require.NotNil(t, state.QueuedAt)
	require.Equal(t, "bootstrap", state.QueueMode)
	queuedAt, mode, err := store.EnqueueTask(task.ID, "resume")
	require.NoError(t, err)
	require.Equal(t, *state.QueuedAt, queuedAt)
	require.Equal(t, "bootstrap", mode)
	mode, err = store.ApplyTaskPause(task.ID)
	require.NoError(t, err)
	require.Equal(t, "bootstrap", mode)
	got, err := store.GetTask(task.ID)
	require.NoError(t, err)
	require.True(t, got.Paused)
	require.False(t, got.Queued)
	require.Nil(t, got.QueuedAt)
	firstRun, deadline, err := store.StampFirstRun(task.ID, 60)
	require.NoError(t, err)
	require.NotNil(t, deadline)
	sameFirstRun, sameDeadline, err := store.StampFirstRun(task.ID, 600)
	require.NoError(t, err)
	require.Equal(t, firstRun, sameFirstRun)
	require.Equal(t, deadline, sameDeadline)
	won, completed, err := store.SetTerminalStatusGuarded(task.ID, "timeout")
	require.NoError(t, err)
	require.True(t, won)
	won, lostStamp, err := store.SetTerminalStatusGuarded(task.ID, "done")
	require.NoError(t, err)
	require.False(t, won)
	require.Zero(t, lostStamp)
	got, err = store.GetTask(task.ID)
	require.NoError(t, err)
	require.Equal(t, "timeout", got.Status)
	require.Equal(t, &completed, got.CompletedAt)
	_, err = store.ApplyTaskAdmission(task.ID, "running", false, "resume", false, "created")
	require.ErrorIs(t, err, sql.ErrNoRows)
	state, err = store.ApplyTaskAdmission(task.ID, "running", false, "resume", false, "timeout")
	require.NoError(t, err)
	require.Nil(t, state.CompletedAt)
	require.Nil(t, state.FirstRunAt)
	require.Nil(t, state.DeadlineAt)
	require.Nil(t, state.QueuedAt)
	require.Empty(t, state.QueueMode)

	failure := errors.New("external preparation failed")
	require.NoError(t, llmStore.InsertLLMRecord(&LLMRecord{TaskID: strconv.FormatInt(task.ID, 10)}))
	_, err = store.DeleteTaskCascadePrepared(task.ID, true, true, true, func(preparation TaskDeletePreparation) error {
		require.Equal(t, task.ExplorationID, preparation.ExplorationID)
		return failure
	})
	require.ErrorIs(t, err, failure)
	got, err = store.GetTask(task.ID)
	require.NoError(t, err)
	require.NotNil(t, got, "failed preparation rolls back deletion")
	require.PanicsWithValue(t, "preparation panic", func() {
		_, _ = store.DeleteTaskCascadePrepared(task.ID, true, true, true, func(TaskDeletePreparation) error {
			panic("preparation panic")
		})
	})
	got, err = store.GetTask(task.ID)
	require.NoError(t, err)
	require.NotNil(t, got, "preparation panic preserves the task")
	// A subsequent deletion must succeed after the panicking callback releases its locks.
	deleted, err := store.DeleteTaskCascadePrepared(task.ID, true, true, true, nil)
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted.LLMRecordsDeleted)
	got, err = store.GetTask(task.ID)
	require.NoError(t, err)
	require.Nil(t, got)
	// A missing row must not look like a successful write with NULL completed_at.
	_, err = store.SetStatus(task.ID, "done")
	require.ErrorIs(t, err, sql.ErrNoRows)
	won, _, err = store.SetTerminalStatusGuarded(task.ID, "timeout")
	require.NoError(t, err)
	require.False(t, won)
}

func TestTaskLifecycleTimestamps(t *testing.T) {
	d, _ := initTestDB(t)
	store := NewTaskStoreWithDB(d)
	task, err := store.CreateTaskWithOptions("timestamps", "goal", TaskCreateOptions{})
	require.NoError(t, err)

	first, deadline, err := store.StampFirstRun(task.ID, 0)
	require.NoError(t, err)
	require.NotZero(t, first)
	require.Nil(t, deadline)
	again, deadline, err := store.StampFirstRun(task.ID, 60)
	require.NoError(t, err)
	require.Equal(t, first, again)
	require.Nil(t, deadline)

	// Concurrent terminal transitions share one winner and one persisted stamp.
	type result struct {
		status    string
		won       bool
		completed time.Time
		err       error
	}
	var wg sync.WaitGroup
	results := []result{{status: "timeout"}, {status: "done"}}
	for i := range results {
		wg.Go(func() {
			r := &results[i]
			r.won, r.completed, r.err = store.SetTerminalStatusGuarded(task.ID, r.status)
		})
	}
	wg.Wait()
	got, err := store.GetTask(task.ID)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.NotNil(t, got.CompletedAt)
	require.NotEqual(t, results[0].won, results[1].won)
	for _, r := range results {
		require.NoError(t, r.err)
		if r.won {
			require.Equal(t, got.Status, r.status)
			require.Equal(t, *got.CompletedAt, r.completed)
		} else {
			require.Zero(t, r.completed)
		}
	}

	completed, err := store.SetStatus(task.ID, "failed")
	require.NoError(t, err)
	require.Equal(t, got.CompletedAt, completed)
	completed, err = store.SetStatus(task.ID, "running")
	require.NoError(t, err)
	require.Nil(t, completed)
	got, err = store.GetTask(task.ID)
	require.NoError(t, err)
	require.Nil(t, got.CompletedAt)
	require.Equal(t, &first, got.FirstRunAt)
	require.Nil(t, got.DeadlineAt)
}

func TestTaskBunLegacyNullDefaults(t *testing.T) {
	d, _ := initTestDB(t)
	store := NewTaskStoreWithDB(&DB{Operator: d.Operator})
	task, err := store.CreateTaskWithOptions("legacy", "defaults", TaskCreateOptions{})
	require.NoError(t, err)
	// Simulate old rows with nullable columns to preserve the previous projection's defaults.
	_, err = d.Core.NewRaw(`ALTER TABLE tasks
		ALTER COLUMN name DROP NOT NULL,
		ALTER COLUMN queue_mode DROP NOT NULL,
		ALTER COLUMN timeout_seconds DROP NOT NULL,
		ALTER COLUMN plan_heartbeat_seconds DROP NOT NULL,
		ALTER COLUMN coverage_enabled DROP NOT NULL`).Exec(t.Context())
	require.NoError(t, err)
	_, err = d.Core.NewUpdate().Table("tasks").Set("name = NULL").Set("queue_mode = NULL").
		Set("timeout_seconds = NULL").Set("plan_heartbeat_seconds = NULL").Set("coverage_enabled = NULL").
		Where("id = ?", task.ID).Exec(t.Context())
	require.NoError(t, err)
	got, err := store.GetTask(task.ID)
	require.NoError(t, err)
	require.Empty(t, got.Name)
	require.Empty(t, got.QueueMode)
	require.Empty(t, got.ParentRef)
	require.Zero(t, got.TimeoutSeconds)
	require.Equal(t, 300, got.PlanHeartbeatSeconds)
	require.True(t, got.CoverageEnabled)
	listed, err := store.ListTasks()
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.Equal(t, got, listed[0])
	updated, err := store.UpdateTask(task.ID, TaskPatch{})
	require.NoError(t, err)
	require.Equal(t, got.PlanHeartbeatSeconds, updated.PlanHeartbeatSeconds)
	require.Equal(t, got.CoverageEnabled, updated.CoverageEnabled)
	_, err = d.Core.NewUpdate().Table("tasks").Set("deleted_at = now()").Where("id = ?", task.ID).Exec(t.Context())
	require.NoError(t, err)
	updated, err = store.UpdateTask(task.ID, TaskPatch{})
	require.NoError(t, err)
	require.Nil(t, updated)
}

func TestTaskQueuePreservesBootstrapAndFIFOPosition(t *testing.T) {
	d, _ := initTestDB(t)

	task, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("queue metadata", "keep first-run mode", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := NewTaskStoreWithDB(d).EnqueueTask(task.ID, "bootstrap"); err != nil {
		t.Fatal(err)
	}
	first, err := NewTaskStoreWithDB(d).GetTask(task.ID)
	if err != nil || first == nil || first.QueuedAt == nil {
		t.Fatalf("first enqueue: task=%+v err=%v", first, err)
	}

	// A follow-up/rerun can try to admit an already queued task as resume. The
	// original bootstrap mode and FIFO timestamp must remain authoritative.
	time.Sleep(time.Millisecond)
	if _, _, err := NewTaskStoreWithDB(d).EnqueueTask(task.ID, "resume"); err != nil {
		t.Fatal(err)
	}
	second, err := NewTaskStoreWithDB(d).GetTask(task.ID)
	if err != nil || second == nil {
		t.Fatalf("second enqueue: task=%+v err=%v", second, err)
	}
	if second.QueueMode != "bootstrap" {
		t.Fatalf("queue mode=%q, want bootstrap", second.QueueMode)
	}
	if second.QueuedAt == nil || !second.QueuedAt.Equal(*first.QueuedAt) {
		t.Fatalf("repeated enqueue moved FIFO position: first=%v second=%v", first.QueuedAt, second.QueuedAt)
	}

	// Pausing a queued task removes it from the queue but keeps its required
	// startup mode. A later requeue receives a new tail position.
	if _, err := NewTaskStoreWithDB(d).ApplyTaskPause(task.ID); err != nil {
		t.Fatal(err)
	}
	paused, err := NewTaskStoreWithDB(d).GetTask(task.ID)
	if err != nil || paused == nil || !paused.Paused || paused.Queued || paused.QueuedAt != nil || paused.QueueMode != "bootstrap" {
		t.Fatalf("paused queue metadata: task=%+v err=%v", paused, err)
	}
	time.Sleep(time.Millisecond)
	if _, _, err := NewTaskStoreWithDB(d).EnqueueTask(task.ID, "bootstrap"); err != nil {
		t.Fatal(err)
	}
	requeued, err := NewTaskStoreWithDB(d).GetTask(task.ID)
	if err != nil || requeued == nil || requeued.QueuedAt == nil {
		t.Fatalf("requeue: task=%+v err=%v", requeued, err)
	}
	if !requeued.QueuedAt.After(*first.QueuedAt) {
		t.Fatalf("requeue did not move to FIFO tail: first=%v requeued=%v", first.QueuedAt, requeued.QueuedAt)
	}
}

func TestTaskListMetricsAll(t *testing.T) {
	d, _ := initTestDB(t)
	store := NewTaskStoreWithDB(&DB{Operator: d.Operator})
	all, err := store.TaskListMetricsAll()
	require.NoError(t, err)
	require.Equal(t, map[int64]TaskListMetrics{}, all)

	// Keep task IDs distinct from exploration IDs to catch incorrect join keys.
	_, err = d.BunDB.DB.Exec(`INSERT INTO explorations(goal) VALUES ('standalone')`)
	require.NoError(t, err)
	task, err := store.CreateTaskWithOptions("task-list-metrics", "goal", TaskCreateOptions{})
	require.NoError(t, err)
	empty, err := store.CreateTaskWithOptions("empty", "goal", TaskCreateOptions{})
	require.NoError(t, err)
	deleted, err := store.CreateTaskWithOptions("deleted", "goal", TaskCreateOptions{})
	require.NoError(t, err)
	_, err = d.BunDB.DB.Exec(`UPDATE tasks SET deleted_at = now() WHERE id = $1`, deleted.ID)
	require.NoError(t, err)

	latestAt := time.Now().Truncate(time.Second)
	_, err = d.BunDB.DB.Exec(`INSERT INTO activity(
		exploration_id, kind, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, created_at
	) VALUES ($1,'tool_result',999,999,999,999,$2),
	         ($1,'result',11,7,3,2,$3), ($1,'result',1,2,NULL,3,$3)`,
		task.ExplorationID, latestAt, latestAt.Add(-time.Second))
	require.NoError(t, err)
	_, err = d.BunDB.DB.Exec(`INSERT INTO exploration_nodes(exploration_id, kind, state) VALUES
		($1,'goal','met'), ($1,'goal','open'), ($1,'goal','abandoned'),
		($1,'intent','running'), ($1,'intent','paused'), ($1,'intent','done')`, task.ExplorationID)
	require.NoError(t, err)
	_, err = d.BunDB.DB.Exec(`INSERT INTO findings(task_id, severity) VALUES
		($1,'critical'), ($1,'high'), ($1,'high'), ($1,'medium'), ($1,'low'), ($1,'unknown')`, task.ID)
	require.NoError(t, err)

	counter := new(taskQueryCounter)
	d.BunDB.AddQueryHook(counter)
	all, err = store.TaskListMetricsAll()
	require.NoError(t, err)
	require.Equal(t, 1, counter.count)
	require.Equal(t, map[int64]TaskListMetrics{
		task.ExplorationID: {
			Tokens:         TokenUsage{InputTokens: 12, OutputTokens: 9, CacheReadTokens: 3, CacheWriteTokens: 5},
			LastActivity:   latestAt.Unix(),
			Goals:          GoalCounts{Total: 3, Met: 1},
			RunningIntents: 1,
			Findings:       FindingSeverityCounts{Critical: 1, High: 2, Medium: 1, Low: 1},
		},
		empty.ExplorationID: {},
	}, all)
}
