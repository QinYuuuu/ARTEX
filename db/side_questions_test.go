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
	"github.com/Autumn-27/artex/sidequestion"
	"github.com/Autumn-27/norma/llm"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func sideFixture(t *testing.T) (*DB, sidequestion.Snapshot) {
	t.Helper()
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	c, err := d.CreateConversation("mainagent", "side persistence", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteConversation(c.ID) })
	s := sidequestion.Snapshot{Parent: sidequestion.Parent{ConversationID: c.ID}, RunID: 1, Version: 1, CapturedAt: time.Now().UTC(), Model: sidequestion.Model{Model: "fixture"}, Request: llm.CompletionRequest{Messages: []llm.Message{llm.UserText("main-only")}}}
	if err = d.SaveSideSnapshot(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	return d, s
}

func TestSideHistoryIdempotencyPagingAndRecovery(t *testing.T) {
	d, s := sideFixture(t)
	ctx := t.Context()
	first, created, err := d.StartSideRequest(ctx, s, "request-0", "question-0")
	if err != nil || !created {
		t.Fatalf("start %v %v", created, err)
	}
	again, created, err := d.StartSideRequest(ctx, s, "request-0", "question-0")
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("dedup %v %v", created, err)
	}
	if _, _, err = d.StartSideRequest(ctx, s, "request-0", "different"); err == nil {
		t.Fatal("conflicting duplicate accepted")
	}
	if _, _, err = d.StartSideRequest(ctx, s, "request-1", "question-1"); !errors.Is(err, ErrSideBusy) {
		t.Fatalf("busy %v", err)
	}
	for i := 0; i < 24; i++ {
		e := first
		if i > 0 {
			e, _, err = d.StartSideRequest(ctx, s, fmt.Sprintf("request-%d", i), fmt.Sprintf("question-%d", i))
			if err != nil {
				t.Fatal(err)
			}
		}
		e.Answer = fmt.Sprintf("answer-%d", i)
		e.Sequence = 1
		e.Status = "completed"
		if ok, err := d.SideRequests().Update(ctx, *e); err != nil || !ok {
			t.Fatalf("finish %v %v", ok, err)
		}
	}
	page, err := d.SideHistory(ctx, s.Parent.Key(), 0, 20)
	if err != nil || len(page) != 20 {
		t.Fatalf("page %d %v", len(page), err)
	}
	tail, err := d.SideHistory(ctx, s.Parent.Key(), page[19].Ordinal, 20)
	if err != nil || len(tail) != 4 || tail[0].Ordinal >= page[19].Ordinal {
		t.Fatalf("tail %+v %v", tail, err)
	}
	replay, err := d.SideReplay(ctx, s.Parent.Key())
	if err != nil || len(replay) != 20 || replay[0].Question != "question-4" || replay[19].Question != "question-23" {
		t.Fatalf("replay %+v %v", replay, err)
	}
	e, _, err := d.StartSideRequest(ctx, s, "unfinished", "partial question")
	if err != nil {
		t.Fatal(err)
	}
	e.Answer = "saved partial"
	e.Sequence = 1
	e.Usage.InputTokens = 17
	if _, err = d.SideRequests().Update(ctx, *e); err != nil {
		t.Fatal(err)
	}
	if err = d.SideRequests().Interrupt(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := d.SideRequest(ctx, e.ID)
	if err != nil || got.Status != "interrupted" || got.Answer != "saved partial" || got.Usage.InputTokens != 17 {
		t.Fatalf("recovery %+v %v", got, err)
	}
	saved, err := d.SideSnapshot(ctx, s.Parent.Key())
	if err != nil || saved.Request.Messages[0].Text() != "main-only" {
		t.Fatalf("snapshot %+v %v", saved, err)
	}
	if _, _, err = d.StartSideRequest(ctx, *saved, "after-restart", "continue"); err != nil {
		t.Fatal(err)
	}
}

func TestSideMemoryPagingClearAndRestart(t *testing.T) {
	d, s := sideFixture(t)
	ctx := t.Context()
	var ordinal int64
	for i := 0; i < 50; i++ {
		e, _, err := d.StartSideRequest(ctx, s, fmt.Sprint(i), "history")
		if err != nil {
			t.Fatal(err)
		}
		e.Status = "completed"
		e.Sequence = 1
		e.Answer = "saved"
		if i == 2 {
			e.Status = "failed"
		}
		if _, err = d.SideRequests().Update(ctx, *e); err != nil {
			t.Fatal(err)
		}
		if i == 29 {
			ordinal = e.Ordinal
		}
	}
	e, _, err := d.StartSideRequest(ctx, s, "admitted", "question")
	if err != nil {
		t.Fatal(err)
	}
	memory := sidequestion.Memory{History: "old decision", Through: ordinal, SnapshotKey: "snapshot", SnapshotSummary: "main evidence", TailStart: 3}
	if err = d.SideRequests().SaveMemory(ctx, *e, memory); err != nil {
		t.Fatal(err)
	}
	var all []sidequestion.Exchange
	for after := int64(0); ; {
		page, err := d.SideRequests().ReplayPage(ctx, *e, after)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		if len(page) > 20 {
			t.Fatal("unbounded page")
		}
		all = append(all, page...)
		after = page[len(page)-1].Ordinal
	}
	if len(all) != 49 {
		t.Fatalf("history missing/duplicated: %d", len(all))
	}
	if err = d.SideRequests().Interrupt(ctx); err != nil {
		t.Fatal(err)
	}
	next, _, err := d.StartSideRequest(ctx, s, "restart", "continue")
	if err != nil {
		t.Fatal(err)
	}
	got, err := d.SideRequests().Memory(ctx, *next)
	if err != nil || got != memory {
		t.Fatalf("memory after restart: %+v %v", got, err)
	}
	page, err := d.SideRequests().ReplayPage(ctx, *next, memory.Through)
	if err != nil || len(page) != 20 || page[0].Ordinal <= ordinal {
		t.Fatalf("summary cursor: %+v %v", page, err)
	}
	if err = d.ClearSideHistory(ctx, s.Parent.Key()); err != nil {
		t.Fatal(err)
	}
	if err = d.SideRequests().SaveMemory(ctx, *next, memory); !errors.Is(err, ErrSideParentGone) {
		t.Fatalf("late memory resurrected: %v", err)
	}
	fresh, _, err := d.StartSideRequest(ctx, s, "after-clear", "fresh")
	if err != nil {
		t.Fatal(err)
	}
	got, err = d.SideRequests().Memory(ctx, *fresh)
	if err != nil || got != (sidequestion.Memory{}) {
		t.Fatalf("memory survived clear: %+v %v", got, err)
	}
	if snapshot, err := d.SideSnapshot(ctx, s.Parent.Key()); err != nil || snapshot.Request.Messages[0].Text() != "main-only" {
		t.Fatal("memory changed main snapshot")
	}
}

func TestSideMemoryClearRace(t *testing.T) {
	d, s := sideFixture(t)
	for i := 0; i < 10; i++ {
		e, _, err := d.StartSideRequest(t.Context(), s, "race", "question")
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := d.ClearSideHistory(t.Context(), s.Parent.Key()); err != nil {
				t.Error(err)
			}
		}()
		go func() {
			defer wg.Done()
			err := d.SideRequests().SaveMemory(t.Context(), *e, sidequestion.Memory{History: "late", Through: e.Ordinal - 1})
			if err != nil && !errors.Is(err, ErrSideParentGone) {
				t.Error(err)
			}
		}()
		wg.Wait()
		var raw []byte
		if err = d.QueryRow(`SELECT memory FROM side_question_sessions WHERE session_key=$1`, s.Parent.Key()).Scan(&raw); err != nil || string(raw) != "{}" {
			t.Fatalf("late cache write: %s %v", raw, err)
		}
	}
}

func TestSideArchiveRowsWithoutNewFields(t *testing.T) {
	d, s := sideFixture(t)
	e, _, err := d.StartSideRequest(t.Context(), s, "legacy", "legacy question")
	if err != nil {
		t.Fatal(err)
	}
	tx, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	rows := map[string]json.RawMessage{}
	for _, table := range []string{"side_question_sessions", "side_question_requests"} {
		var raw []byte
		if err = tx.QueryRow(`SELECT json_agg(t) FROM `+table+` t WHERE session_key=$1`, s.Parent.Key()).Scan(&raw); err != nil {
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
	if _, err = tx.Exec(`DELETE FROM side_question_sessions WHERE session_key=$1`, s.Parent.Key()); err != nil {
		t.Fatal(err)
	}
	var snapshot dto.TaskArchiveSnapshot
	for name, raw := range rows {
		if err := snapshot.SetTable(name, raw, 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := (&taskArchiveStoreImpl{db: d}).restoreArchiveSideQuestions(tx, snapshot.Tables.SideQuestionSessions, snapshot.Tables.SideQuestionRequests); err != nil {
		t.Fatal(err)
	}
	var info, memory []byte
	if err = tx.QueryRow(`SELECT context_info,memory FROM side_question_requests r JOIN side_question_sessions s USING(session_key) WHERE r.id=$1`, e.ID).Scan(&info, &memory); err != nil || string(info) != "{}" || string(memory) != "{}" {
		t.Fatalf("legacy defaults: %s %s %v", info, memory, err)
	}
}

func TestSideClearLateWritersAndDeletedParent(t *testing.T) {
	d, s := sideFixture(t)
	ctx := t.Context()
	store := d.SideRequests()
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
			if _, err := d.SideRequests().Update(ctx, copy); err != nil {
				t.Error(err)
			}
		}()
		wg.Wait()
		if row, err := store.Request(ctx, e.ID); err != nil || row != nil {
			t.Fatalf("cleared answer resurrected: %+v %v", row, err)
		}
		e.Sequence = 2
		e.Status = "completed"
		if ok, err := d.SideRequests().Update(ctx, *e); err != nil || ok {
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
	if err = d.DeleteConversation(s.Parent.ConversationID); err != nil {
		t.Fatal(err)
	}
	if err = store.SaveSnapshot(ctx, s); !errors.Is(err, ErrSideParentGone) {
		t.Fatalf("deleted parent restored: %v", err)
	}
	if got, err = store.Snapshot(ctx, s.Parent.Key()); err != nil || got != nil {
		t.Fatalf("delete cascade: %+v %v", got, err)
	}
}

func TestSideRequestStoreReadsPersistedRequest(t *testing.T) {
	d, _ := initTestDB(t)
	conversation, err := d.CreateConversation("mainagent", "side request store", nil)
	require.NoError(t, err)
	snapshot := dto.SideQuestionSnapshot{
		Parent: dto.SideQuestionParent{ConversationID: conversation.ID},
		RunID:  1, Version: 1, CapturedAt: time.Now().UTC(),
		Model: dto.SideQuestionModel{Model: "fixture"},
	}
	store := d.SideRequests()
	require.NoError(t, store.SaveSnapshot(t.Context(), snapshot))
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
	updated, err := d.SideRequests().Update(t.Context(), *request)
	require.NoError(t, err)
	require.True(t, updated)

	got, err := store.Request(t.Context(), request.ID)
	require.NoError(t, err)
	expected, err := d.SideRequest(t.Context(), request.ID)
	require.NoError(t, err)
	require.Equal(t, expected, got)
	require.Equal(t, "partial answer", got.Answer)
	require.EqualValues(t, 3, got.Sequence)
	require.EqualValues(t, 17, got.Usage.InputTokens)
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
	updated, err = d.SideRequests().Update(t.Context(), *request)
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
