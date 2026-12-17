package llm

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	mockclient "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/llm/client"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func fixture(t *testing.T) (*service, *mockdb.MockLLMStore, *mockclient.MockClient, *[]string) {
	t.Helper()
	store := mockdb.NewMockLLMStore(t)
	client := mockclient.NewMockClient(t)
	var events []string
	models := mockruntime.NewMockModelRuntime(t)
	models.EXPECT().Current().Return(llmruntime.ConfigFrom(dto.LLMConfig{Provider: "openai", APIKey: "global-key"}), "global-key", true).Maybe()
	models.EXPECT().InvalidateProfiles().Run(func() { events = append(events, "invalidate") }).Maybe()
	models.EXPECT().ReapplyActive().Run(func() { events = append(events, "reapply") }).Maybe()
	models.EXPECT().ApplyRetryPolicy().Run(func() { events = append(events, "retry") }).Maybe()
	models.EXPECT().Apply(mock.Anything, mock.Anything).Run(func(dto.ModelConfig, string) { events = append(events, "apply") }).Return(nil).Maybe()
	models.EXPECT().ActiveConfig().Run(func() { events = append(events, "load") }).Return(dto.ModelConfig{}, "default", true).Maybe()
	models.EXPECT().HealthSnapshot().Return(nil).Maybe()
	models.EXPECT().ResetHealth(mock.Anything).Maybe()
	s := &service{
		store: store, client: client,
		registry: mockruntime.NewMockTaskRegistry(t),
		models:   models,
	}
	return s, store, client, &events
}

func TestProfileHasAPIKeyReadsCurrentProfileForEachBinding(t *testing.T) {
	store := mockdb.NewMockLLMStore(t)
	id := int64(9)
	mock.InOrder(
		store.EXPECT().ProfileByID(id).Return(nil, nil).Once(),
		store.EXPECT().ProfileByID(id).Return(&db.LLMProfile{APIKey: " key "}, nil).Once(),
		store.EXPECT().ProfileByID(id).Return(&db.LLMProfile{APIKey: " \n "}, nil).Once(),
	)
	require.False(t, ProfileHasAPIKey(nil, id))
	require.False(t, ProfileHasAPIKey(store, id))
	require.True(t, ProfileHasAPIKey(store, id))
	require.False(t, ProfileHasAPIKey(store, id))
}

func TestSaveProfileDefaultsAndNormalization(t *testing.T) {
	no := false
	for _, tc := range []struct {
		format, field string
		streaming     *bool
		wantStream    bool
		wantField     string
	}{
		{"openai", "max_completion_tokens", nil, true, "max_completion_tokens"},
		{"openai", "invalid", &no, false, ""},
		{"anthropic", "max_completion_tokens", nil, true, ""},
		{"openai-responses", "max_completion_tokens", nil, true, ""},
	} {
		t.Run(tc.format+tc.field, func(t *testing.T) {
			s, store, _, events := fixture(t)
			store.On("SaveProfile", mock.Anything).Run(func(args mock.Arguments) {
				p := args.Get(0).(*db.LLMProfile)
				require.Equal(t, tc.wantStream, p.Streaming)
				require.Equal(t, tc.wantField, p.MaxTokensField)
				require.Zero(t, p.MaxTokens)
				require.Equal(t, "", p.APIKey)
				*events = append(*events, "persist")
			}).Return(int64(9), nil)
			id, err := s.SaveProfile(t.Context(), dto.LLMProfileInput{Format: tc.format, MaxTokens: -7, MaxTokensField: tc.field, Streaming: tc.streaming})
			require.NoError(t, err)
			require.EqualValues(t, 9, id)
			require.Equal(t, []string{"persist", "invalidate", "reapply"}, *events)
		})
	}
}

func TestProfileWriteFailuresDoNotPublishState(t *testing.T) {
	boom := errors.New("write failed")
	t.Run("save", func(t *testing.T) {
		s, store, _, events := fixture(t)
		store.On("SaveProfile", mock.Anything).Return(int64(0), boom)
		_, err := s.SaveProfile(t.Context(), dto.LLMProfileInput{})
		require.ErrorIs(t, err, boom)
		require.Empty(t, *events)
	})
	t.Run("activate", func(t *testing.T) {
		s, store, _, events := fixture(t)
		store.On("SetActiveProfile", int64(7)).Return(boom)
		require.ErrorIs(t, s.ActivateProfile(t.Context(), 7), boom)
		require.Empty(t, *events)
	})
	t.Run("retry", func(t *testing.T) {
		s, store, _, events := fixture(t)
		store.On("SetLLMRetryPolicy", mock.Anything).Return(boom)
		_, err := s.SaveRetryPolicy(t.Context(), dto.LLMRetryPolicy{})
		require.ErrorIs(t, err, boom)
		require.Empty(t, *events)
	})
}

func TestDeleteProfileErrorMappingAndPublicationOrder(t *testing.T) {
	for _, tc := range []struct {
		err  error
		kind apperrors.Kind
	}{
		{db.ErrActiveLLMProfileDelete, apperrors.Conflict},
		{db.ErrLLMProfileReferencesChanged, apperrors.Conflict},
		{context.DeadlineExceeded, apperrors.Conflict},
		{db.ErrLLMProfileNotFound, apperrors.NotFound},
	} {
		t.Run(tc.err.Error(), func(t *testing.T) {
			s, store, _, events := fixture(t)
			store.On("DeleteProfileContext", mock.Anything, int64(7)).Return(tc.err)
			err := s.DeleteProfile(t.Context(), 7)
			var app *apperrors.Error
			require.ErrorAs(t, err, &app)
			require.Equal(t, tc.kind, app.Kind)
			require.Empty(t, *events)
		})
	}
	store := mockdb.NewMockLLMStore(t)
	models := mockruntime.NewMockModelRuntime(t)
	registry := mockruntime.NewMockTaskRegistry(t)
	s := &service{store: store, models: models, registry: registry}
	mock.InOrder(
		store.EXPECT().DeleteProfileContext(t.Context(), int64(7)).Return(nil).Once(),
		models.EXPECT().InvalidateProfiles().Once(),
		models.EXPECT().ResetHealth(int64(7)).Once(),
		registry.EXPECT().RestoreAfterLLMProfileDelete().Once(),
		models.EXPECT().ReapplyActive().Once(),
	)
	require.NoError(t, s.DeleteProfile(t.Context(), 7))
}

func TestConfigurePreservesOmittedProfileOptions(t *testing.T) {
	s, store, client, events := fixture(t)
	retry := db.RetryOverride{Stream: db.RetryRule{Attempts: 3}}
	store.On("ListProfiles").Return([]*db.LLMProfile{{ID: 7, Name: "default", Priority: 9, PoolExclude: true, Streaming: false,
		MaxTokens: 4096, MaxTokensField: "max_completion_tokens", SessionHeaderKey: "X-Session", Retry: retry}}, nil)
	client.On("Validate", mock.Anything).Run(func(args mock.Arguments) {
		c := args.Get(0).(dto.LLMConfig)
		require.Equal(t, "global-key", c.APIKey)
		require.Equal(t, 1000, c.ContextWindowK)
		require.Equal(t, "https://example.invalid/v1", c.BaseURL)
	}).Return(nil)
	store.On("SaveProfile", mock.Anything).Run(func(args mock.Arguments) {
		p := args.Get(0).(*db.LLMProfile)
		require.EqualValues(t, 7, p.ID)
		require.Equal(t, 9, p.Priority)
		require.True(t, p.PoolExclude)
		require.False(t, p.Streaming)
		require.Equal(t, 4096, p.MaxTokens)
		require.Equal(t, "max_completion_tokens", p.MaxTokensField)
		require.Equal(t, "X-Session", p.SessionHeaderKey)
		require.Equal(t, retry, p.Retry)
		*events = append(*events, "save")
	}).Return(int64(7), nil)
	store.On("SetActiveProfile", int64(7)).Run(func(mock.Arguments) { *events = append(*events, "activate") }).Return(nil)
	_, err := s.Configure(t.Context(), dto.LLMConfigInput{Provider: " openai ", BaseURL: "https://example.invalid/v1/chat/completions/", ContextWindowK: 2001})
	require.NoError(t, err)
	require.Equal(t, []string{"save", "activate", "invalidate", "load", "apply"}, *events)
}

func TestConfigureStopsAfterFailedPersistence(t *testing.T) {
	s, store, client, events := fixture(t)
	client.On("Validate", mock.Anything).Return(nil)
	store.On("ListProfiles").Return([]*db.LLMProfile(nil), nil)
	store.On("SaveProfile", mock.Anything).Return(int64(0), errors.New("disk full"))
	_, err := s.Configure(t.Context(), dto.LLMConfigInput{Provider: "openai"})
	require.ErrorContains(t, err, "persist provider failed: disk full")
	require.Empty(t, *events)
}

func TestConnectionKeyAndHeaderPrecedence(t *testing.T) {
	id := int64(7)
	no := false
	for _, tc := range []struct{ name, key, header, storedKey, wantKey, wantHeader string }{
		{"form", "form-key", "X-Form", "stored-key", "form-key", "X-Form"},
		{"stored", "", "", "stored-key", "stored-key", "X-Stored"},
		{"global", "", "", "", "global-key", "X-Stored"},
		{"mixed", "form-key", "", "stored-key", "form-key", "X-Stored"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, store, client, _ := fixture(t)
			if tc.key == "" || tc.header == "" {
				store.On("ProfileByID", id).Return(&db.LLMProfile{APIKey: tc.storedKey, SessionHeaderKey: "X-Stored"}, nil)
			}
			client.On("Test", mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
				c := args.Get(1).(dto.LLMConfig)
				require.Equal(t, tc.wantKey, c.APIKey)
				require.Equal(t, tc.wantHeader, c.SessionHeaderKey)
				require.False(t, c.Streaming)
				require.Equal(t, "disabled", c.ThinkingType)
				require.Equal(t, "high", c.ReasoningEffort)
			}).Return(15*time.Millisecond, strings.Repeat("好", 201), nil)
			out, err := s.Test(t.Context(), dto.LLMTestInput{Provider: "openai", APIKey: tc.key, SessionHeaderKey: tc.header, ProfileID: &id,
				Streaming: &no, ThinkingType: "disabled", ReasoningEffort: "high"})
			require.NoError(t, err)
			require.True(t, out.OK)
			require.EqualValues(t, 15, *out.LatencyMS)
			require.Equal(t, strings.Repeat("好", 200)+"…", out.Reply)
		})
	}
}

func TestModelsRequiresFormOrStoredKey(t *testing.T) {
	s, _, _, _ := fixture(t)
	out, err := s.Models(t.Context(), dto.LLMModelsInput{})
	require.NoError(t, err)
	require.False(t, out.OK)
	require.Equal(t, "未提供 API Key", out.Error)
	// The global model key must not silently be reused for a different model-list endpoint.
}

func TestRecordValidationAndErrorSemantics(t *testing.T) {
	s, store, _, _ := fixture(t)
	_, err := s.DeleteRecords(t.Context(), " \t ")
	require.ErrorContains(t, err, "missing task")
	store.On("DeleteLLMRecords", "7").Return(int64(3), nil)
	n, err := s.DeleteRecords(t.Context(), " 7 ")
	require.NoError(t, err)
	require.EqualValues(t, 3, n)
	store.On("GetLLMRecord", int64(7)).Return((*db.LLMRecord)(nil), errors.New("backend failure"))
	_, err = s.Record(t.Context(), 7)
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.NotFound, app.Kind)
	require.Equal(t, "not found", err.Error())
	empty := &service{}
	models, err := empty.TokenByModel(t.Context(), "7")
	require.NoError(t, err)
	require.NotNil(t, models)
	require.Empty(t, models)
	_, err = empty.TokenByModel(t.Context(), " ")
	require.ErrorContains(t, err, "missing task")
}

func TestRetryPolicyPublicationOrderAndReadback(t *testing.T) {
	s, store, _, events := fixture(t)
	in := dto.LLMRetryPolicy{Connect: dto.RetryRule{Attempts: 999}}
	store.On("SetLLMRetryPolicy", retryPolicyRecord(in)).Run(func(mock.Arguments) { *events = append(*events, "persist") }).Return(nil)
	store.On("LLMRetryPolicy").Run(func(mock.Arguments) { *events = append(*events, "readback") }).Return(retryPolicyRecord(in).Clamped())
	out, err := s.SaveRetryPolicy(t.Context(), in)
	require.NoError(t, err)
	require.Equal(t, 20, out.Connect.Attempts)
	require.Equal(t, []string{"persist", "retry", "invalidate", "reapply", "readback"}, *events)
}

func TestPoolHealthAndReset(t *testing.T) {
	s, store, _, events := fixture(t)
	settings := mockdb.NewMockSettingsStore(t)
	settings.EXPECT().GetBool("llm_pool_enabled", false).Return(true).Twice()
	settings.EXPECT().GetBool("llm_pool_bind_fallback", false).Return(false).Twice()
	s.settings = settings
	store.On("ListProfiles").Return([]*db.LLMProfile{{ID: 7, Name: "degraded"}, {ID: 8, IsDefault: true}}, nil)
	out, err := s.Pool(t.Context())
	require.NoError(t, err)
	require.True(t, out.Enabled)
	require.Equal(t, "8", out.Chain[0].ProfileID)
	require.Equal(t, "ok", out.Chain[1].State)
	_, err = s.ResetPool(t.Context(), 0)
	require.NoError(t, err)
	require.Empty(t, *events)
}
