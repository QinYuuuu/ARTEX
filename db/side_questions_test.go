package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/norma/llm"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func sideFixture(t *testing.T) (*DB, SideRequestStore, dto.SideQuestionSnapshot) {
	t.Helper()
	d, _ := initTestDB(t)
	conversations := &conversationStore{db: d}
	c, err := conversations.CreateConversation("mainagent", "side persistence", nil)
	require.NoError(t, err)
	store := &sideRequestStore{db: d}
	snapshot := dto.SideQuestionSnapshot{
		Parent:     dto.SideQuestionParent{ConversationID: c.ID},
		RunID:      1,
		Version:    1,
		CapturedAt: time.Now().UTC(),
		Model:      dto.SideQuestionModel{Model: "fixture"},
		Request:    llm.CompletionRequest{Messages: []llm.Message{llm.UserText("main-only")}},
	}
	require.NoError(t, store.SaveSnapshot(t.Context(), snapshot))
	return d, store, snapshot
}

func TestSideHistoryIdempotencyPagingAndRecovery(t *testing.T) {
	_, store, s := sideFixture(t)
	ctx := t.Context()
	first, created, err := store.Start(ctx, s, "request-0", "question-0")
	if err != nil || !created {
		t.Fatalf("start %v %v", created, err)
	}
	again, created, err := store.Start(ctx, s, "request-0", "question-0")
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("dedup %v %v", created, err)
	}
	if _, _, err = store.Start(ctx, s, "request-0", "different"); err == nil {
		t.Fatal("conflicting duplicate accepted")
	}
	if _, _, err = store.Start(ctx, s, "request-1", "question-1"); !errors.Is(err, ErrSideBusy) {
		t.Fatalf("busy %v", err)
	}
	for i := 0; i < 24; i++ {
		e := first
		if i > 0 {
			e, _, err = store.Start(ctx, s, fmt.Sprintf("request-%d", i), fmt.Sprintf("question-%d", i))
			if err != nil {
				t.Fatal(err)
			}
		}
		e.Answer = fmt.Sprintf("answer-%d", i)
		e.Sequence = 1
		e.Status = "completed"
		if ok, err := store.Update(ctx, *e); err != nil || !ok {
			t.Fatalf("finish %v %v", ok, err)
		}
	}
	page, err := store.History(ctx, s.Parent.Key(), 0, 20)
	if err != nil || len(page) != 20 {
		t.Fatalf("page %d %v", len(page), err)
	}
	tail, err := store.History(ctx, s.Parent.Key(), page[19].Ordinal, 20)
	if err != nil || len(tail) != 4 || tail[0].Ordinal >= page[19].Ordinal {
		t.Fatalf("tail %+v %v", tail, err)
	}
	for i, item := range append(page, tail...) {
		require.Equal(t, fmt.Sprintf("question-%d", 23-i), item.Question)
	}
	e, _, err := store.Start(ctx, s, "unfinished", "partial question")
	if err != nil {
		t.Fatal(err)
	}
	e.Answer = "saved partial"
	e.Sequence = 1
	e.Usage.InputTokens = 17
	if _, err = store.Update(ctx, *e); err != nil {
		t.Fatal(err)
	}
	if err = store.Interrupt(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := store.Request(ctx, e.ID)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "interrupted", got.Status)
	require.Equal(t, e.Sequence+1, got.Sequence)
	require.Equal(t, e.Answer, got.Answer)
	require.Equal(t, e.Usage, got.Usage)
	e.Sequence = got.Sequence + 1
	e.Status = "completed"
	updated, err := store.Update(ctx, *e)
	require.NoError(t, err)
	require.False(t, updated)
	saved, err := store.Snapshot(ctx, s.Parent.Key())
	if err != nil || saved.Request.Messages[0].Text() != "main-only" {
		t.Fatalf("snapshot %+v %v", saved, err)
	}
	if _, _, err = store.Start(ctx, *saved, "after-restart", "continue"); err != nil {
		t.Fatal(err)
	}
}

func TestSideMemoryPagingClearAndRestart(t *testing.T) {
	_, store, s := sideFixture(t)
	ctx := t.Context()
	var ordinal int64
	var completed []dto.SideRequest
	for i := 0; i < 50; i++ {
		e, _, err := store.Start(ctx, s, fmt.Sprint(i), "history")
		if err != nil {
			t.Fatal(err)
		}
		e.Status = "completed"
		e.Sequence = 1
		e.Answer = "saved"
		if i == 2 {
			e.Status = "failed"
		} else {
			completed = append(completed, *e)
		}
		if _, err = store.Update(ctx, *e); err != nil {
			t.Fatal(err)
		}
		if i == 29 {
			ordinal = e.Ordinal
		}
	}
	e, _, err := store.Start(ctx, s, "admitted", "question")
	if err != nil {
		t.Fatal(err)
	}
	memory := dto.SideQuestionMemory{History: "old decision", Through: ordinal, SnapshotKey: "snapshot", SnapshotSummary: "main evidence", TailStart: 3}
	if err = store.SaveMemory(ctx, *e, memory); err != nil {
		t.Fatal(err)
	}
	var all []dto.SideRequest
	for after := int64(0); ; {
		page, err := store.ReplayPage(ctx, *e, after)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			require.Nil(t, page)
			break
		}
		require.LessOrEqual(t, len(page), 20)
		require.Greater(t, page[0].Ordinal, after)
		all = append(all, page...)
		after = page[len(page)-1].Ordinal
	}
	require.Equal(t, completed, all)
	if err = store.Interrupt(ctx); err != nil {
		t.Fatal(err)
	}
	next, _, err := store.Start(ctx, s, "restart", "continue")
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.Memory(ctx, *next)
	if err != nil || got != memory {
		t.Fatalf("memory after restart: %+v %v", got, err)
	}
	page, err := store.ReplayPage(ctx, *next, memory.Through)
	if err != nil || len(page) != 20 || page[0].Ordinal <= ordinal {
		t.Fatalf("summary cursor: %+v %v", page, err)
	}
	if err = store.Clear(ctx, s.Parent.Key()); err != nil {
		t.Fatal(err)
	}
	if err = store.SaveMemory(ctx, *next, memory); !errors.Is(err, ErrSideParentGone) {
		t.Fatalf("late memory resurrected: %v", err)
	}
	fresh, _, err := store.Start(ctx, s, "after-clear", "fresh")
	if err != nil {
		t.Fatal(err)
	}
	got, err = store.Memory(ctx, *fresh)
	if err != nil || got != (dto.SideQuestionMemory{}) {
		t.Fatalf("memory survived clear: %+v %v", got, err)
	}
	if snapshot, err := store.Snapshot(ctx, s.Parent.Key()); err != nil || snapshot.Request.Messages[0].Text() != "main-only" {
		t.Fatal("memory changed main snapshot")
	}
}

func TestSideClearRollsBackGenerationAndMemoryOnDeleteFailure(t *testing.T) {
	d, store, snapshot := sideFixture(t)
	ctx := t.Context()
	request, _, err := store.Start(ctx, snapshot, "rollback", "question")
	require.NoError(t, err)
	memory := dto.SideQuestionMemory{History: "keep this summary"}
	require.NoError(t, store.SaveMemory(ctx, *request, memory))

	// Force the delete to fail after Clear has updated the session.
	_, err = d.BunDB.DB.ExecContext(ctx, `CREATE TABLE side_delete_blocker (request_id TEXT REFERENCES side_question_requests(id))`)
	require.NoError(t, err)
	_, err = d.BunDB.DB.ExecContext(ctx, `INSERT INTO side_delete_blocker VALUES ($1)`, request.ID)
	require.NoError(t, err)
	require.Error(t, store.Clear(ctx, snapshot.Parent.Key()))

	existing, err := store.Existing(ctx, snapshot.Parent.Key(), request.ClientID)
	require.NoError(t, err)
	require.Equal(t, request, existing)
	got, err := store.Memory(ctx, *request)
	require.NoError(t, err)
	require.Equal(t, memory, got)
}

func TestSideMemoryClearRace(t *testing.T) {
	d, store, s := sideFixture(t)
	for i := 0; i < 10; i++ {
		e, _, err := store.Start(t.Context(), s, "race", "question")
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := store.Clear(t.Context(), s.Parent.Key()); err != nil {
				t.Error(err)
			}
		}()
		go func() {
			defer wg.Done()
			err := store.SaveMemory(t.Context(), *e, dto.SideQuestionMemory{History: "late", Through: e.Ordinal - 1})
			if err != nil && !errors.Is(err, ErrSideParentGone) {
				t.Error(err)
			}
		}()
		wg.Wait()
		var raw []byte
		if err = d.BunDB.DB.QueryRow(`SELECT memory FROM side_question_sessions WHERE session_key=$1`, s.Parent.Key()).Scan(&raw); err != nil || string(raw) != "{}" {
			t.Fatalf("late cache write: %s %v", raw, err)
		}
	}
}

func TestSideArchiveRowsWithoutNewFields(t *testing.T) {
	d, store, s := sideFixture(t)
	e, _, err := store.Start(t.Context(), s, "legacy", "legacy question")
	if err != nil {
		t.Fatal(err)
	}
	tx, err := d.Core.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	rows := map[string]json.RawMessage{}
	for _, table := range []string{"side_question_sessions", "side_question_requests"} {
		var raw []byte
		if err = tx.QueryRow(`SELECT json_agg(t) FROM `+table+` t WHERE session_key=?`, s.Parent.Key()).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var items []map[string]json.RawMessage
		if err = json.Unmarshal(raw, &items); err != nil {
			t.Fatal(err)
		}
		for _, item := range items {
			delete(item, "memory")
			delete(item, "context_info")
		}
		rows[table], err = json.Marshal(items)
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err = tx.Exec(`DELETE FROM side_question_sessions WHERE session_key=?`, s.Parent.Key()); err != nil {
		t.Fatal(err)
	}
	var snapshot dto.TaskArchiveSnapshot
	for name, raw := range rows {
		if err := snapshot.SetTable(name, raw, 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := restoreArchiveSideQuestions(t.Context(), tx, snapshot.Tables.SideQuestionSessions, snapshot.Tables.SideQuestionRequests); err != nil {
		t.Fatal(err)
	}
	var info, memory []byte
	if err = tx.QueryRow(`SELECT context_info,memory FROM side_question_requests r JOIN side_question_sessions s USING(session_key) WHERE r.id=?`, e.ID).Scan(&info, &memory); err != nil || string(info) != "{}" || string(memory) != "{}" {
		t.Fatalf("legacy defaults: %s %s %v", info, memory, err)
	}
}

func TestSideClearLateWritersAndDeletedParent(t *testing.T) {
	d, store, s := sideFixture(t)
	ctx := t.Context()
	for i := 0; i < 10; i++ {
		e, _, err := store.Start(ctx, s, "same-client", "question")
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := store.Clear(ctx, s.Parent.Key()); err != nil {
				t.Error(err)
			}
		}()
		go func() {
			defer wg.Done()
			copy := *e
			copy.Sequence = 1
			copy.Answer = "late"
			copy.Status = "completed"
			if _, err := store.Update(ctx, copy); err != nil {
				t.Error(err)
			}
		}()
		wg.Wait()
		if row, err := store.Request(ctx, e.ID); err != nil || row != nil {
			t.Fatalf("cleared answer resurrected: %+v %v", row, err)
		}
		e.Sequence = 2
		e.Status = "completed"
		if ok, err := store.Update(ctx, *e); err != nil || ok {
			t.Fatalf("late update %v %v", ok, err)
		}
	}
	s.Version = 3
	if err := store.SaveSnapshot(ctx, s); err != nil {
		t.Fatal(err)
	}
	s.Version = 2
	if err := store.SaveSnapshot(ctx, s); err != nil {
		t.Fatal(err)
	}
	got, err := store.Snapshot(ctx, s.Parent.Key())
	if err != nil || got.Version != 3 {
		t.Fatalf("older version won: %+v %v", got, err)
	}
	conversations := &conversationStore{db: d}
	if err = conversations.DeleteConversation(s.Parent.ConversationID); err != nil {
		t.Fatal(err)
	}
	if err = store.SaveSnapshot(ctx, s); !errors.Is(err, ErrSideParentGone) {
		t.Fatalf("deleted parent restored: %v", err)
	}
	if got, err = store.Snapshot(ctx, s.Parent.Key()); err != nil || got != nil {
		t.Fatalf("delete cascade: %+v %v", got, err)
	}
}

func TestSideRequestStoreReads(t *testing.T) {
	_, store, snapshot := sideFixture(t)
	saved, err := store.Snapshot(t.Context(), snapshot.Parent.Key())
	require.NoError(t, err)
	require.Equal(t, snapshot, *saved)
	missingSnapshot, err := store.Snapshot(t.Context(), "missing-session")
	require.NoError(t, err)
	require.Nil(t, missingSnapshot)
	empty, err := store.History(t.Context(), snapshot.Parent.Key(), 0, 21)
	require.NoError(t, err)
	require.Equal(t, []dto.SideRequest{}, empty)
	current, err := store.Current(t.Context(), snapshot.Parent.Key())
	require.NoError(t, err)
	require.Nil(t, current)
	request, created, err := store.Start(t.Context(), snapshot, "store-read", "question")
	require.NoError(t, err)
	require.True(t, created)
	existing, err := store.Existing(t.Context(), snapshot.Parent.Key(), "store-read")
	require.NoError(t, err)
	require.Equal(t, request, existing)
	missing, err := store.Existing(t.Context(), snapshot.Parent.Key(), "missing")
	require.NoError(t, err)
	require.Nil(t, missing)
	request.Answer = "partial answer"
	request.Sequence = 3
	request.Usage.InputTokens = 17
	request.Context = dto.SideQuestionContextInfo{Phase: "answer", RecentExchanges: 2}
	updated, err := store.Update(t.Context(), *request)
	require.NoError(t, err)
	require.True(t, updated)

	stale := *request
	stale.Answer = "stale answer"
	updated, err = store.Update(t.Context(), stale)
	require.NoError(t, err)
	require.False(t, updated)

	got, err := store.Request(t.Context(), request.ID)
	require.NoError(t, err)
	require.Equal(t, request, got)
	history, err := store.History(t.Context(), snapshot.Parent.Key(), 0, 21)
	require.NoError(t, err)
	require.Equal(t, []dto.SideRequest{*got}, history)
	current, err = store.Current(t.Context(), snapshot.Parent.Key())
	require.NoError(t, err)
	require.Equal(t, got, current)
	before, err := store.History(t.Context(), snapshot.Parent.Key(), got.Ordinal, 21)
	require.NoError(t, err)
	require.Empty(t, before)
	other, err := store.History(t.Context(), "other-session", 0, 21)
	require.NoError(t, err)
	require.Equal(t, []dto.SideRequest{}, other)
	current, err = store.Current(t.Context(), "other-session")
	require.NoError(t, err)
	require.Nil(t, current)

	request.Status = "completed"
	request.Sequence++
	updated, err = store.Update(t.Context(), *request)
	require.NoError(t, err)
	require.True(t, updated)
	current, err = store.Current(t.Context(), snapshot.Parent.Key())
	require.NoError(t, err)
	require.Nil(t, current)

	missing, err = store.Request(t.Context(), uuid.NewString())
	require.NoError(t, err)
	require.Nil(t, missing)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = store.Request(ctx, request.ID)
	require.ErrorIs(t, err, context.Canceled)
	_, err = store.History(ctx, snapshot.Parent.Key(), 0, 21)
	require.ErrorIs(t, err, context.Canceled)
	_, err = store.Current(ctx, snapshot.Parent.Key())
	require.ErrorIs(t, err, context.Canceled)
	_, err = store.Snapshot(ctx, snapshot.Parent.Key())
	require.ErrorIs(t, err, context.Canceled)
}

func TestSideConcurrentStartAndStoppedIntent(t *testing.T) {
	d, _ := initTestDB(t)
	task, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("side", "history", TaskCreateOptions{})
	require.NoError(t, err)
	es := NewExplorationNodeStoreWithDB(d)
	intent, err := es.AddIntent(task.ExplorationID, nil, 1, nil, "planner")
	require.NoError(t, err)
	store := &sideRequestStore{db: d}
	ctx := t.Context()
	snapshot := dto.SideQuestionSnapshot{Parent: dto.SideQuestionParent{TaskID: task.ID, ExplorationID: task.ExplorationID, IntentID: intent}, CapturedAt: time.Now(), RunID: 1, Version: 1}
	require.NoError(t, store.SaveSnapshot(ctx, snapshot))
	type result struct {
		request *dto.SideRequest
		created bool
		err     error
	}
	results := make([]result, 6)
	var wg sync.WaitGroup
	for i := range results {
		wg.Go(func() {
			r := &results[i]
			r.request, r.created, r.err = store.Start(ctx, snapshot, "same", "owner's ?0")
		})
	}
	wg.Wait()
	created := 0
	for _, r := range results {
		require.NoError(t, r.err)
		require.NotNil(t, r.request)
		require.Equal(t, results[0].request.ID, r.request.ID)
		if r.created {
			created++
		}
	}
	require.Equal(t, 1, created)
	history, err := store.History(ctx, snapshot.Parent.Key(), 0, 0)
	require.NoError(t, err)
	require.Equal(t, []dto.SideRequest{}, history)
	require.NoError(t, es.SetIntentState(task.ExplorationID, intent, "stopped"))
	snapshot.Version++
	require.ErrorIs(t, store.SaveSnapshot(ctx, snapshot), ErrSideParentGone)
	_, _, err = store.Start(ctx, snapshot, "same", "owner's ?0")
	require.ErrorIs(t, err, ErrSideParentGone)
}
