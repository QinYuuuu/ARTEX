package db

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestLLMHealthRecoveryByProfile(t *testing.T) {
	d, _ := initTestDB(t)
	pg := &DB{Operator: d.Operator}
	store := &modelRuntimeStore{db: pg}
	id, err := NewLLMStoreWithDB(pg).SaveProfile(&LLMProfile{Name: "one", Format: "openai", Model: "m", APIKey: "key"})
	require.NoError(t, err)
	other, err := NewLLMStoreWithDB(pg).SaveProfile(&LLMProfile{Name: "two", Format: "openai", Model: "m", APIKey: "key"})
	require.NoError(t, err)
	var now time.Time
	require.NoError(t, d.BunDB.DB.QueryRow("SELECT now()").Scan(&now))
	future, past := now.Add(time.Hour), now.Add(-time.Hour)
	require.NoError(t, store.SaveLLMHealth(LLMHealth{ProfileID: id, OpenUntil: &future, LastError: "old"}))
	require.NoError(t, store.SaveLLMHealth(LLMHealth{ProfileID: other, OpenUntil: &past}))
	require.NoError(t, store.SaveLLMHealth(LLMHealth{ProfileID: id, Fails: 3, Trips: 2, OpenUntil: &future, LastAt: past, LastError: "can't connect"}))
	require.Error(t, store.SaveLLMHealth(LLMHealth{ProfileID: id, LastError: "bad\x00text"}))
	rows, err := store.LoadLLMHealth()
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, id, rows[0].ProfileID)
	require.Equal(t, 3, rows[0].Fails)
	require.Equal(t, 2, rows[0].Trips)
	require.Equal(t, "can't connect", rows[0].LastError)
	require.True(t, rows[0].OpenUntil.Equal(future))
	require.False(t, rows[0].LastAt.Before(now))
	require.NoError(t, store.SaveLLMHealth(LLMHealth{ProfileID: id}))
	require.NoError(t, store.SaveLLMHealth(LLMHealth{ProfileID: other, OpenUntil: &future}))
	rows, err = store.LoadLLMHealth()
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, other, rows[0].ProfileID)
	require.NoError(t, store.ClearLLMHealth(other))
	rows, err = store.LoadLLMHealth()
	require.NoError(t, err)
	require.Nil(t, rows)
	var remaining int64
	require.NoError(t, d.BunDB.DB.QueryRow("SELECT profile_id FROM llm_profile_health WHERE open_until IS NULL").Scan(&remaining))
	require.Equal(t, id, remaining)
}
