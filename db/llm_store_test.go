package db

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLLMStoreProfileAndRecordContracts(t *testing.T) {
	d, _ := initTestDB(t)
	store := d.LLM()
	first := &LLMProfile{Name: "first", Format: "openai", Model: "local", APIKey: "secret-1234", Streaming: true,
		Retry: RetryOverride{Connect: RetryRule{Attempts: 999}}}
	id, err := store.SaveProfile(first)
	require.NoError(t, err)
	got, err := store.ProfileByID(id)
	require.NoError(t, err)
	require.Equal(t, "secret-1234", got.APIKey)
	require.Equal(t, 20, got.Retry.Connect.Attempts)
	got.APIKey = ""
	got.Streaming = false
	got.MaxTokens = 4096
	got.MaxTokensField = "max_completion_tokens"
	_, err = store.SaveProfile(got)
	require.NoError(t, err)
	got, err = store.ProfileByID(id)
	require.NoError(t, err)
	require.Equal(t, "secret-1234", got.APIKey)
	require.False(t, got.Streaming)
	require.Equal(t, 4096, got.MaxTokens)
	profiles, err := store.ListProfiles()
	require.NoError(t, err)
	require.Len(t, profiles, 1)
	require.Empty(t, profiles[0].APIKey)
	require.Equal(t, "…1234", profiles[0].APIKeyHint)
	require.NoError(t, store.SetActiveProfile(id))
	require.ErrorIs(t, store.DeleteProfileContext(t.Context(), id), ErrActiveLLMProfileDelete)
	other, err := store.SaveProfile(&LLMProfile{Name: "other", Format: "openai", Model: "other", APIKey: "k"})
	require.NoError(t, err)
	require.NoError(t, store.SetActiveProfile(other))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, store.DeleteProfileContext(ctx, id), context.Canceled)
	require.NoError(t, store.DeleteProfileContext(t.Context(), id))
	require.ErrorIs(t, store.DeleteProfileContext(t.Context(), id), ErrLLMProfileNotFound)

	policy := LLMRetryPolicy{Stream: RetryRule{Attempts: 88, IntervalMS: -1}, Breaker: RetryRule{Attempts: 4}}
	require.NoError(t, store.SetLLMRetryPolicy(policy))
	require.Equal(t, policy.Clamped(), store.LLMRetryPolicy())
	require.NoError(t, d.EnsureLLMRecordsTable())
	require.NoError(t, d.EnsureLLMUsageTable())
	tasks, err := store.LLMTasks()
	require.NoError(t, err)
	require.Nil(t, tasks)
	rows, total, err := store.ListLLMRecords("", "", "", 0, 50)
	require.NoError(t, err)
	require.NotNil(t, rows)
	require.Zero(t, total)
	for _, task := range []string{"7", "70", ""} {
		require.NoError(t, d.InsertLLMRecord(&LLMRecord{Model: "local", TaskID: task, SessionID: "conversation-1", Status: "ok",
			RequestBody: "request", ResponseBody: "response", RawRequest: "raw-request", RawResponse: "raw-response"}))
	}
	rows, total, err = store.ListLLMRecords("local", "versation", "7", -1, 0)
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, rows, 1)
	require.Empty(t, rows[0].RequestBody)
	require.Empty(t, rows[0].RawRequest)
	record, err := store.GetLLMRecord(rows[0].ID)
	require.NoError(t, err)
	require.Equal(t, "raw-request", record.RawRequest)
	require.Equal(t, "raw-response", record.RawResponse)
	tasks, err = store.LLMTasks()
	require.NoError(t, err)
	require.Len(t, tasks, 2)
	deleted, err := store.DeleteLLMRecords("7")
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)
	rows, total, err = store.ListLLMRecords("", "", "70", 0, 50)
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, rows, 1)
	models, err := store.TokenByModel("7")
	require.NoError(t, err)
	require.NotNil(t, models)
	require.Empty(t, models)
}
