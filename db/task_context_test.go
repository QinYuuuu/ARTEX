package db

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestTaskLLMProfileMutationsLockTaskBeforeProfile(t *testing.T) {
	d, dsn := initTestDB(t)

	suffix := time.Now().UnixNano()
	profiles := NewLLMStoreWithDB(d)
	first, err := profiles.SaveProfile(&LLMProfile{
		Name: fmt.Sprintf("lock-order-first-%d", suffix), Format: "openai", Model: "first", APIKey: "test-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := profiles.SaveProfile(&LLMProfile{
		Name: fmt.Sprintf("lock-order-second-%d", suffix), Format: "openai", Model: "second", APIKey: "test-key",
	})
	if err != nil {
		_ = profiles.DeleteProfileContext(t.Context(), first)
		t.Fatal(err)
	}
	task, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("LLM lock order", "verify concurrent mutation locks", TaskCreateOptions{
		LLMProfileIDs: []int64{first, second},
	})
	if err != nil {
		_ = profiles.DeleteProfileContext(t.Context(), first)
		_ = profiles.DeleteProfileContext(t.Context(), second)
		t.Fatal(err)
	}

	replaceDB, replacePID := openSingleConnectionTestDB(t, dsn)
	replaceBlocker, err := d.BunDB.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer replaceBlocker.Rollback()
	if _, err := replaceBlocker.Exec(`SELECT id FROM tasks WHERE id=$1 FOR UPDATE`, task.ID); err != nil {
		replaceBlocker.Rollback()
		t.Fatal(err)
	}
	replaceDone := make(chan error, 1)
	go func() {
		replaceDone <- NewTaskStoreWithDB(replaceDB).ReplaceTaskLLMProfiles(task.ID, []int64{second, first}, second)
	}()
	if err := waitForBackendBlock(d, replacePID, replaceDone); err != nil {
		replaceBlocker.Rollback()
		t.Fatal(err)
	}
	assertProfilesUnlocked(t, d, first, second)
	if err := replaceBlocker.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := waitForOperationResult(replaceDone); err != nil {
		t.Fatalf("replace chain: %v", err)
	}

	deleteDB, deletePID := openSingleConnectionTestDB(t, dsn)
	deleteBlocker, err := d.BunDB.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer deleteBlocker.Rollback()
	if _, err := deleteBlocker.Exec(`SELECT id FROM tasks WHERE id=$1 FOR UPDATE`, task.ID); err != nil {
		deleteBlocker.Rollback()
		t.Fatal(err)
	}
	deleteDone := make(chan error, 1)
	go func() {
		deleteDone <- NewLLMStoreWithDB(deleteDB).DeleteProfileContext(t.Context(), second)
	}()
	if err := waitForBackendBlock(d, deletePID, deleteDone); err != nil {
		deleteBlocker.Rollback()
		t.Fatal(err)
	}
	assertProfilesUnlocked(t, d, second)
	if err := deleteBlocker.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := waitForOperationResult(deleteDone); err != nil {
		t.Fatalf("delete profile: %v", err)
	}

	got, err := NewTaskStoreWithDB(d).GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveLLMProfileID == nil || *got.ActiveLLMProfileID != first {
		t.Fatalf("deleting the active profile did not select its successor: %+v", got)
	}
}

func TestDeleteProfileLocksNonTaskReferencesBeforeProfile(t *testing.T) {
	t.Run("agent", func(t *testing.T) {
		d, dsn := initTestDB(t)

		suffix := time.Now().UnixNano()
		profiles := NewLLMStoreWithDB(d)
		profileID, err := profiles.SaveProfile(&LLMProfile{
			Name: fmt.Sprintf("agent-lock-profile-%d", suffix), Format: "openai", Model: "agent-lock", APIKey: "test-key",
		})
		if err != nil {
			t.Fatal(err)
		}
		agents := NewAgentStoreWithDB(d)
		agent, err := agents.CreateAgent(fmt.Sprintf("lock_agent_%d", suffix), "lock agent", "")
		if err != nil {
			_ = profiles.DeleteProfileContext(t.Context(), profileID)
			t.Fatal(err)
		}
		if err := agents.SetAgentLLMProfile(agent.Key, &profileID); err != nil {
			_ = agents.DeleteAgent(agent.Key)
			_ = profiles.DeleteProfileContext(t.Context(), profileID)
			t.Fatal(err)
		}

		blocker, err := d.BunDB.DB.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer blocker.Rollback()
		if _, err := blocker.Exec(`SELECT id FROM agents WHERE id=$1 FOR UPDATE`, agent.ID); err != nil {
			t.Fatal(err)
		}
		deleteDB, deletePID := openSingleConnectionTestDB(t, dsn)
		deleteDone := make(chan error, 1)
		go func() { deleteDone <- NewLLMStoreWithDB(deleteDB).DeleteProfileContext(t.Context(), profileID) }()
		if err := waitForBackendBlock(d, deletePID, deleteDone); err != nil {
			blocker.Rollback()
			t.Fatal(err)
		}
		assertProfilesUnlocked(t, d, profileID)
		if err := blocker.Rollback(); err != nil {
			t.Fatal(err)
		}
		if err := waitForOperationResult(deleteDone); err != nil {
			t.Fatalf("delete agent profile: %v", err)
		}
		got, err := agents.GetAgentByKey(agent.Key)
		if err != nil || got == nil || got.LLMProfileID != nil {
			t.Fatalf("agent binding was not cleared: agent=%+v err=%v", got, err)
		}
	})

	t.Run("conversation", func(t *testing.T) {
		d, dsn := initTestDB(t)

		suffix := time.Now().UnixNano()
		profiles := NewLLMStoreWithDB(d)
		profileID, err := profiles.SaveProfile(&LLMProfile{
			Name: fmt.Sprintf("conversation-lock-profile-%d", suffix), Format: "openai", Model: "conversation-lock", APIKey: "test-key",
		})
		if err != nil {
			t.Fatal(err)
		}
		conversations := &conversationStore{db: d}
		conversation, err := conversations.CreateConversation("planner", "lock conversation", &profileID)
		if err != nil {
			_ = profiles.DeleteProfileContext(t.Context(), profileID)
			t.Fatal(err)
		}

		blocker, err := d.BunDB.DB.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer blocker.Rollback()
		if _, err := blocker.Exec(`SELECT id FROM conversations WHERE id=$1 FOR UPDATE`, conversation.ID); err != nil {
			t.Fatal(err)
		}
		deleteDB, deletePID := openSingleConnectionTestDB(t, dsn)
		deleteDone := make(chan error, 1)
		go func() { deleteDone <- NewLLMStoreWithDB(deleteDB).DeleteProfileContext(t.Context(), profileID) }()
		if err := waitForBackendBlock(d, deletePID, deleteDone); err != nil {
			blocker.Rollback()
			t.Fatal(err)
		}
		assertProfilesUnlocked(t, d, profileID)
		if err := blocker.Rollback(); err != nil {
			t.Fatal(err)
		}
		if err := waitForOperationResult(deleteDone); err != nil {
			t.Fatalf("delete conversation profile: %v", err)
		}
		got, err := conversations.GetConversation(conversation.ID)
		if err != nil || got == nil || got.LLMProfileID != nil {
			t.Fatalf("conversation binding was not cleared: conversation=%+v err=%v", got, err)
		}
	})
}

func TestNonTaskProfileBindings(t *testing.T) {
	d, _ := initTestDB(t)
	agents := NewAgentStoreWithDB(d)
	conversations := &conversationStore{db: d}
	agent, err := agents.CreateAgent("binding", "Binding", "")
	require.NoError(t, err)
	chat, err := conversations.CreateConversation(agent.Key, "binding", nil)
	require.NoError(t, err)
	profiles := NewLLMStoreWithDB(d)
	profileID, err := profiles.SaveProfile(&LLMProfile{Name: "binding", Format: "openai", Model: "local"})
	require.NoError(t, err)

	missing := int64(-1)
	require.NoError(t, agents.SetAgentLLMProfile("missing-agent", &missing))
	require.NoError(t, conversations.UpdateConversationProfile(-1, &missing))

	checkBindings := func(want *int64) {
		t.Helper()
		a, err := agents.GetAgentByKey(agent.Key)
		require.NoError(t, err)
		require.NotNil(t, a)
		require.Equal(t, want, a.LLMProfileID)
		c, err := conversations.GetConversation(chat.ID)
		require.NoError(t, err)
		require.NotNil(t, c)
		require.Equal(t, want, c.LLMProfileID)
	}
	require.NoError(t, agents.SetAgentLLMProfile(agent.Key, &profileID))
	require.NoError(t, conversations.UpdateConversationProfile(chat.ID, &profileID))
	checkBindings(&profileID)
	require.ErrorIs(t, agents.SetAgentLLMProfile(agent.Key, &missing), ErrLLMProfileNotFound)
	require.ErrorIs(t, conversations.UpdateConversationProfile(chat.ID, &missing), ErrLLMProfileNotFound)
	checkBindings(&profileID)
	require.NoError(t, agents.SetAgentLLMProfile(agent.Key, nil))
	require.NoError(t, conversations.UpdateConversationProfile(chat.ID, nil))
	checkBindings(nil)
}

func TestNonTaskProfileMutationsLockReferenceBeforeProfile(t *testing.T) {
	t.Run("agent", func(t *testing.T) {
		d, dsn := initTestDB(t)

		suffix := time.Now().UnixNano()
		profiles := NewLLMStoreWithDB(d)
		profileID, err := profiles.SaveProfile(&LLMProfile{
			Name: fmt.Sprintf("agent-write-lock-profile-%d", suffix), Format: "openai", Model: "agent-write-lock", APIKey: "test-key",
		})
		if err != nil {
			t.Fatal(err)
		}
		agents := NewAgentStoreWithDB(d)
		agent, err := agents.CreateAgent(fmt.Sprintf("write_lock_agent_%d", suffix), "write lock agent", "")
		if err != nil {
			_ = profiles.DeleteProfileContext(t.Context(), profileID)
			t.Fatal(err)
		}

		blocker, err := d.BunDB.DB.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer blocker.Rollback()
		if _, err := blocker.Exec(`SELECT id FROM agents WHERE id=$1 FOR UPDATE`, agent.ID); err != nil {
			t.Fatal(err)
		}
		mutationDB, mutationPID := openSingleConnectionTestDB(t, dsn)
		mutationDone := make(chan error, 1)
		go func() { mutationDone <- NewAgentStoreWithDB(mutationDB).SetAgentLLMProfile(agent.Key, &profileID) }()
		if err := waitForBackendBlock(d, mutationPID, mutationDone); err != nil {
			blocker.Rollback()
			t.Fatal(err)
		}
		assertProfilesUnlocked(t, d, profileID)
		if err := blocker.Rollback(); err != nil {
			t.Fatal(err)
		}
		if err := waitForOperationResult(mutationDone); err != nil {
			t.Fatalf("bind agent profile: %v", err)
		}
	})

	t.Run("conversation", func(t *testing.T) {
		d, dsn := initTestDB(t)

		suffix := time.Now().UnixNano()
		profiles := NewLLMStoreWithDB(d)
		profileID, err := profiles.SaveProfile(&LLMProfile{
			Name: fmt.Sprintf("conversation-write-lock-profile-%d", suffix), Format: "openai", Model: "conversation-write-lock", APIKey: "test-key",
		})
		if err != nil {
			t.Fatal(err)
		}
		conversations := &conversationStore{db: d}
		conversation, err := conversations.CreateConversation("planner", "write lock conversation", nil)
		if err != nil {
			_ = profiles.DeleteProfileContext(t.Context(), profileID)
			t.Fatal(err)
		}

		blocker, err := d.BunDB.DB.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer blocker.Rollback()
		if _, err := blocker.Exec(`SELECT id FROM conversations WHERE id=$1 FOR UPDATE`, conversation.ID); err != nil {
			t.Fatal(err)
		}
		mutationDB, mutationPID := openSingleConnectionTestDB(t, dsn)
		mutationDone := make(chan error, 1)
		go func() {
			conversations := &conversationStore{db: mutationDB}
			mutationDone <- conversations.UpdateConversationProfile(conversation.ID, &profileID)
		}()
		if err := waitForBackendBlock(d, mutationPID, mutationDone); err != nil {
			blocker.Rollback()
			t.Fatal(err)
		}
		assertProfilesUnlocked(t, d, profileID)
		if err := blocker.Rollback(); err != nil {
			t.Fatal(err)
		}
		if err := waitForOperationResult(mutationDone); err != nil {
			t.Fatalf("bind conversation profile: %v", err)
		}
	})
}

func TestCreateConversationAndDeleteProfileDoNotDeadlock(t *testing.T) {
	d, dsn := initTestDB(t)

	suffix := time.Now().UnixNano()
	profiles := NewLLMStoreWithDB(d)
	profileID, err := profiles.SaveProfile(&LLMProfile{
		Name: fmt.Sprintf("conversation-create-race-profile-%d", suffix), Format: "openai", Model: "conversation-create-race", APIKey: "test-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	title := fmt.Sprintf("conversation create race %d", suffix)

	profileBlocker, err := d.BunDB.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer profileBlocker.Rollback()
	if _, err := profileBlocker.Exec(`SELECT id FROM llm_profiles WHERE id=$1 FOR UPDATE`, profileID); err != nil {
		t.Fatal(err)
	}

	createDB, createPID := openSingleConnectionTestDB(t, dsn)
	type createResult struct {
		conversation *Conversation
		err          error
	}
	createDone := make(chan createResult, 1)
	createStatus := make(chan error, 1)
	go func() {
		conversations := &conversationStore{db: createDB}
		conversation, err := conversations.CreateConversation("planner", title, &profileID)
		createDone <- createResult{conversation: conversation, err: err}
		createStatus <- err
	}()
	if err := waitForBackendBlock(d, createPID, createStatus); err != nil {
		profileBlocker.Rollback()
		t.Fatal(err)
	}

	deleteDB, deletePID := openSingleConnectionTestDB(t, dsn)
	deleteDone := make(chan error, 1)
	go func() { deleteDone <- NewLLMStoreWithDB(deleteDB).DeleteProfileContext(t.Context(), profileID) }()
	if err := waitForBackendBlock(d, deletePID, deleteDone); err != nil {
		profileBlocker.Rollback()
		t.Fatal(err)
	}
	if err := profileBlocker.Rollback(); err != nil {
		t.Fatal(err)
	}

	var created createResult
	select {
	case created = <-createDone:
	case <-time.After(12 * time.Second):
		t.Fatal("timed out waiting for conversation creation")
	}
	if err := waitForOperationResult(deleteDone); err != nil {
		t.Fatalf("delete profile during conversation creation: %v", err)
	}
	var persisted int
	if err := d.BunDB.DB.QueryRow(`SELECT count(*) FROM conversations WHERE title=$1`, title).Scan(&persisted); err != nil {
		t.Fatal(err)
	}
	if created.err == nil {
		if created.conversation == nil || persisted != 1 {
			t.Fatalf("successful creation was not committed atomically: conversation=%+v count=%d", created.conversation, persisted)
		}
	} else if persisted != 0 {
		t.Fatalf("failed creation left a partial conversation row: err=%v count=%d", created.err, persisted)
	}
}

func TestDeleteProfileRetriesReferenceCommittedAfterInitialScan(t *testing.T) {
	d, dsn := initTestDB(t)

	suffix := time.Now().UnixNano()
	profiles := NewLLMStoreWithDB(d)
	profileID, err := profiles.SaveProfile(&LLMProfile{
		Name: fmt.Sprintf("late-reference-profile-%d", suffix), Format: "openai", Model: "late-reference", APIKey: "test-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	task, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("late profile reference", "exercise delete retry", TaskCreateOptions{})
	if err != nil {
		_ = profiles.DeleteProfileContext(t.Context(), profileID)
		t.Fatal(err)
	}

	// Keep the new reference uncommitted while deletion takes its initial
	// READ COMMITTED snapshot. The task is therefore absent from the first lock
	// set, while its FK KEY SHARE lock makes deletion wait at the profile row.
	referenceTx, err := d.BunDB.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer referenceTx.Rollback()
	if _, err := referenceTx.Exec(`UPDATE tasks
SET llm_profile_id=$2, active_llm_profile_id=$2
WHERE id=$1`, task.ID, profileID); err != nil {
		t.Fatal(err)
	}
	if _, err := referenceTx.Exec(`INSERT INTO task_llm_profiles(task_id, profile_id, position)
VALUES ($1,$2,0)`, task.ID, profileID); err != nil {
		t.Fatal(err)
	}

	deleteDB, deletePID := openSingleConnectionTestDB(t, dsn)
	deleteDone := make(chan error, 1)
	go func() { deleteDone <- NewLLMStoreWithDB(deleteDB).DeleteProfileContext(t.Context(), profileID) }()
	if err := waitForBackendBlock(d, deletePID, deleteDone); err != nil {
		referenceTx.Rollback()
		t.Fatal(err)
	}
	if err := referenceTx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := waitForOperationResult(deleteDone); err != nil {
		t.Fatalf("delete profile after late reference: %v", err)
	}

	got, err := NewTaskStoreWithDB(d).GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveLLMProfileID != nil || len(got.LLMProfileIDs) != 0 || got.LLMChainRevision != 1 {
		t.Fatalf("late task reference was not handled by a locked retry: %+v", got)
	}
}

func assertProfilesUnlocked(t *testing.T, d *DB, profileIDs ...int64) {
	t.Helper()
	probe, err := d.BunDB.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Rollback()
	for _, profileID := range profileIDs {
		var lockedID int64
		if err := probe.QueryRow(`SELECT id FROM llm_profiles WHERE id=$1 FOR UPDATE NOWAIT`, profileID).Scan(&lockedID); err != nil {
			t.Fatalf("profile %d was locked before the task row: %v", profileID, err)
		}
	}
}

func TestTruncateUTF8PreservesValidEncoding(t *testing.T) {
	t.Parallel()
	input := strings.Repeat("额度不足", 400)
	got := truncateUTF8(input, 1000)
	if len(got) > 1000 {
		t.Fatalf("truncated value has %d bytes, want at most 1000", len(got))
	}
	if !utf8.ValidString(got) {
		t.Fatalf("truncated value is not valid UTF-8: %q", got[len(got)-8:])
	}
}

func TestTruncateUTF8RepairsInvalidInput(t *testing.T) {
	t.Parallel()
	got := truncateUTF8("bad\xffvalue", 1000)
	if !utf8.ValidString(got) {
		t.Fatalf("repaired value is not valid UTF-8: %q", got)
	}
}
