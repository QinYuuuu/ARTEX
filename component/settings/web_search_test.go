package settings

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Autumn-27/artex/builder/websearch"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
	"github.com/stretchr/testify/require"
)

type probeFunc func(context.Context, websearch.Config, string, int) (int, error)

func (f probeFunc) Probe(ctx context.Context, cfg websearch.Config, query string, limit int) (int, error) {
	return f(ctx, cfg, query, limit)
}

func TestWebSearchSavedFallbackAndUnsavedOverrides(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   dto.WebSearchTestInput
		want websearch.Config
	}{
		{"saved keys with direct proxy", dto.WebSearchTestInput{}, websearch.Config{Backend: "tavily", BraveAPIKey: "saved-brave", TavilyAPIKey: "saved-tavily"}},
		{"whitespace fallback", dto.WebSearchTestInput{Backend: " \n", BraveKey: " ", TavilyKey: "\n", Proxy: " "}, websearch.Config{Backend: "tavily", BraveAPIKey: "saved-brave", TavilyAPIKey: "saved-tavily"}},
		{"form overrides", dto.WebSearchTestInput{Backend: " brave-free ", BraveKey: " new-brave ", TavilyKey: "new-tavily", Proxy: " http://proxy:80 "}, websearch.Config{Backend: " brave-free ", BraveAPIKey: " new-brave ", TavilyAPIKey: "new-tavily", Proxy: "http://proxy:80"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.settingsState.State.Publish(dto.WebSearchUpdate{Backend: ptr("tavily"), BraveKey: ptr("saved-brave"), TavilyKey: ptr("saved-tavily"), Proxy: ptr("http://saved:80")})
			before := f.settingsState.Snapshot()
			var probeCtx context.Context
			f.s.search = probeFunc(func(ctx context.Context, cfg websearch.Config, query string, limit int) (int, error) {
				probeCtx = ctx
				require.Equal(t, tc.want, cfg)
				require.Equal(t, "test", query)
				require.Equal(t, 3, limit)
				deadline, ok := ctx.Deadline()
				require.True(t, ok)
				require.InDelta(t, 30, time.Until(deadline).Seconds(), 1)
				return 2, nil
			})
			out := f.s.TestWebSearch(t.Context(), tc.in)
			require.Equal(t, dto.WebSearchTestResult{OK: true, Count: 2, Backend: tc.want.Backend}, out)
			require.Equal(t, before, f.settingsState.Snapshot())
			require.Empty(t, f.events)
			require.Empty(t, f.store.values)
			require.ErrorIs(t, probeCtx.Err(), context.Canceled, "release the timeout context after probing")
		})
	}
}

func TestWebSearchDeepSeekCredentialsAndTimeout(t *testing.T) {
	for _, tc := range []struct {
		name    string
		profile *db.LLMProfile
		err     error
	}{
		{"active profile", &db.LLMProfile{BaseURL: "http://local", APIKey: "test-key", Model: "test-model"}, nil},
		{"no profile", nil, nil},
		{"read error", &db.LLMProfile{APIKey: "ignored"}, errors.New("read failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.store.profile = tc.profile
			f.store.profileError = tc.err
			f.s.search = probeFunc(func(ctx context.Context, cfg websearch.Config, query string, limit int) (int, error) {
				require.Equal(t, " deepseek ", cfg.Backend)
				if tc.profile != nil && tc.err == nil {
					require.Equal(t, tc.profile.BaseURL, cfg.DeepSeekBaseURL)
					require.Equal(t, tc.profile.APIKey, cfg.DeepSeekAPIKey)
					require.Equal(t, tc.profile.Model, cfg.DeepSeekModel)
				} else {
					require.Empty(t, cfg.DeepSeekBaseURL)
					require.Empty(t, cfg.DeepSeekAPIKey)
					require.Empty(t, cfg.DeepSeekModel)
				}
				require.Equal(t, "DeepSeek company official website", query)
				require.Equal(t, 3, limit)
				deadline, ok := ctx.Deadline()
				require.True(t, ok)
				require.InDelta(t, 120, time.Until(deadline).Seconds(), 1)
				return 1, nil
			})
			require.True(t, f.s.TestWebSearch(t.Context(), dto.WebSearchTestInput{Backend: " deepseek "}).OK)
			require.Empty(t, f.events)
		})
	}
}

func TestWebSearchFailuresAndRequestCancellation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		count int
		err   error
		want  string
	}{
		{"empty", 0, nil, "搜索返回 0 条结果（可能被限流或代理不通）"},
		{"provider", 2, errors.New("probe failed"), "probe failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.s.search = probeFunc(func(context.Context, websearch.Config, string, int) (int, error) { return tc.count, tc.err })
			require.Equal(t, dto.WebSearchTestResult{Backend: "ddgs", Error: tc.want}, f.s.TestWebSearch(t.Context(), dto.WebSearchTestInput{}))
		})
	}
	f := newFixture(t)
	f.s.search = probeFunc(func(ctx context.Context, _ websearch.Config, _ string, _ int) (int, error) { return 0, ctx.Err() })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	out := f.s.TestWebSearch(ctx, dto.WebSearchTestInput{})
	require.False(t, out.OK)
	require.Equal(t, context.Canceled.Error(), out.Error)
}
func TestSearchPublicationPreservesPartialWriteBoundaries(t *testing.T) {
	old := dto.WebSearchState{WebSearchBackend: "tavily", BraveKey: "old-brave", TavilyKey: "old-tavily", WebSearchProxy: "old-proxy"}
	for i, failKey := range []string{settingWebSearchOn, settingWebSearchBackend, settingBraveKey, settingTavilyKey, settingWebSearchProxy} {
		t.Run(failKey, func(t *testing.T) {
			f := newFixture(t)
			state := &settingsruntime.State{}
			state.Publish(dto.WebSearchUpdate{Backend: &old.WebSearchBackend, BraveKey: &old.BraveKey, TavilyKey: &old.TavilyKey, Proxy: &old.WebSearchProxy})
			f.s.state = state
			f.store.failKey = failKey
			_, err := f.s.Update(t.Context(), dto.SettingsPatch{
				WebSearchEnabled: ptr(true), WebSearchBackend: ptr("ddgs"),
				BraveKey: ptr("new-brave"), TavilyKey: ptr("new-tavily"), WebSearchProxy: ptr("new-proxy"),
			})
			require.EqualError(t, err, "write failed")
			want := old
			// Enabled/backend publish together only after both writes succeed.
			if i >= 2 {
				want.WebSearchEnabled, want.WebSearchBackend = true, "ddgs"
			}
			if i >= 3 {
				want.BraveKey = "new-brave"
			}
			if i >= 4 {
				want.TavilyKey = "new-tavily"
			}
			require.Equal(t, want, state.Snapshot())
			if i > 0 {
				require.Equal(t, "true", f.store.values[settingWebSearchOn], "earlier writes are not rolled back")
			}
			require.NotContains(t, f.events, "rebuild")
		})
	}
}
