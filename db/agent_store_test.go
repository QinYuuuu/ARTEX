package db_test

import (
	"testing"

	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestAgentStoreAtomicPromptAndProfileBinding(t *testing.T) {
	pg := tests.InitTestDB(t)
	store := db.NewAgentStoreWithDB(pg)
	a, err := store.CreateAgent("rollback", "Rollback", "")
	require.NoError(t, err)
	// Reject publishing the new prompt pointer after its version row was inserted.
	_, err = pg.BunDB.DB.Exec(`ALTER TABLE agents ADD CONSTRAINT test_prompt_publish CHECK (key <> 'rollback' OR current_prompt_id IS NULL)`)
	require.NoError(t, err)
	_, err = store.SavePrompt(a.ID, "template", "note", "ui")
	require.Error(t, err)
	versions, err := store.ListPromptVersions(a.ID)
	require.NoError(t, err)
	require.Empty(t, versions)
	prompt, err := store.CurrentPrompt(a.ID)
	require.NoError(t, err)
	require.Empty(t, prompt)
	_, err = pg.BunDB.DB.Exec(`ALTER TABLE agents DROP CONSTRAINT test_prompt_publish`)
	require.NoError(t, err)
	version, err := store.SavePrompt(a.ID, "first", "note", "ui")
	require.NoError(t, err)
	require.Equal(t, 1, version)
	require.NoError(t, store.SeedPromptIfEmpty(a.ID, "must not overwrite"))
	prompt, err = store.CurrentPrompt(a.ID)
	require.NoError(t, err)
	require.Equal(t, "first", prompt)
	version, err = store.ResetPromptToDefault(a.ID, "default")
	require.NoError(t, err)
	require.Equal(t, 2, version)
	err = store.SetAgentLLMProfile(a.Key, new(int64(9223372036854775807)))
	require.ErrorIs(t, err, db.ErrLLMProfileNotFound)
	got, err := store.GetAgentByKey(a.Key)
	require.NoError(t, err)
	require.Nil(t, got.LLMProfileID)
	require.NoError(t, pg.BunDB.Ping(), "the store borrows the owner's connection")
}
