package intercept

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	mockclient "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/llm/client"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	llmclient "github.com/Autumn-27/artex/builder/llm/client"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const reviewReply = `{"decision":"deny","comment":"实际操作：修改文件；成功后的后果：覆盖已有内容；命中规则：D1"}`

func TestReviewerSelectsProfileAndParsesReply(t *testing.T) {
	for _, configured := range []int64{0, 7} {
		t.Run(map[int64]string{0: "active", 7: "explicit"}[configured], func(t *testing.T) {
			profiles := mockdb.NewMockLLMStore(t)
			models := mockclient.NewMockReviewClient(t)
			e := &engine{profiles: profiles, models: models}
			input := dto.InterceptReviewInput{Version: 4, Tool: "Write", Arguments: json.RawMessage(`{"path":"report"}`)}
			if configured == 0 {
				profiles.EXPECT().ActiveProfile().Return(&db.LLMProfile{ID: 7}, nil).Once()
			}
			models.EXPECT().Complete(t.Context(), int64(7), "policy", input).Return(reviewReply, nil).Once()
			out, err := e.review(t.Context(), configured, "policy", input)
			require.NoError(t, err)
			require.Equal(t, int64(7), out.ProfileID)
			require.Equal(t, "deny", out.Action)
			require.Contains(t, out.Message, "命中规则：D1")
		})
	}
}

func TestReviewerErrorsPreserveEffectiveProfile(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		active                    int64
		storeErr, errorFromClient error
		reply, wantError          string
		wantProfile               int64
	}{
		{name: "no active profile", wantError: "未配置可用的裁判模型"},
		{name: "active lookup failed", storeErr: errors.New("lookup failed"), wantError: "未配置可用的裁判模型"},
		{name: "unavailable", active: 7, errorFromClient: llmclient.ErrReviewModelUnavailable, wantError: "裁判模型 profile 7 不可用", wantProfile: 7},
		{name: "transport", active: 7, errorFromClient: context.DeadlineExceeded, wantError: context.DeadlineExceeded.Error(), wantProfile: 7},
		{name: "invalid reply", active: 7, reply: "not JSON", wantProfile: 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profiles := mockdb.NewMockLLMStore(t)
			models := mockclient.NewMockReviewClient(t)
			var profile *db.LLMProfile
			if tc.active != 0 {
				profile = &db.LLMProfile{ID: tc.active}
			}
			profiles.EXPECT().ActiveProfile().Return(profile, tc.storeErr).Once()
			if tc.active != 0 {
				models.EXPECT().Complete(mock.Anything, tc.active, "policy", dto.InterceptReviewInput{}).Return(tc.reply, tc.errorFromClient).Once()
			}
			out, err := (&engine{profiles: profiles, models: models}).review(t.Context(), 0, "policy", dto.InterceptReviewInput{})
			require.Error(t, err)
			if tc.wantError != "" {
				require.EqualError(t, err, tc.wantError)
			}
			require.Equal(t, tc.wantProfile, out.ProfileID)
			require.Empty(t, out.Action)
		})
	}
}

// These tests construct the private component with mocked infrastructure only.
func judgeSettings(t *testing.T, enabled bool, values map[string]string) *mockdb.MockSettingsStore {
	t.Helper()
	settings := mockdb.NewMockSettingsStore(t)
	settings.EXPECT().GetBool(settingJudgeEnabled, false).Return(enabled).Once()
	settings.EXPECT().GetSetting(mock.Anything).RunAndReturn(func(key string) (string, bool, error) {
		value, ok := values[key]
		return value, ok, nil
	})
	return settings
}

func TestJudgeClientFailurePolicies(t *testing.T) {
	for _, action := range []string{"allow", "ask", "deny"} {
		t.Run(action, func(t *testing.T) {
			models := mockclient.NewMockReviewClient(t)
			settings := judgeSettings(t, true, map[string]string{settingJudgeProfileID: "9", settingJudgeFailAction: action, settingJudgeAskTimeoutSecs: "42", settingJudgeAskTimeoutAction: "allow"})
			models.EXPECT().Ready().Return(true).Once()
			var requestCtx context.Context
			models.EXPECT().Complete(mock.Anything, int64(9), mock.Anything, mock.Anything).RunAndReturn(func(ctx context.Context, _ int64, prompt string, input dto.InterceptReviewInput) (string, error) {
				requestCtx = ctx
				deadline, ok := ctx.Deadline()
				require.True(t, ok)
				require.InDelta(t, defaultJudgeTimeoutSecs, time.Until(deadline).Seconds(), 1)
				require.Contains(t, prompt, "decision")
				require.Equal(t, "Read", input.Tool)
				require.JSONEq(t, `{"path":"report"}`, string(input.Arguments))
				return "", context.DeadlineExceeded
			}).Once()
			out, handled := (&engine{models: models, settings: settings}).Judge(t.Context(), "Read", json.RawMessage(`{"path":"report"}`))
			require.True(t, handled)
			require.Equal(t, action, out.Action)
			require.True(t, out.ModelFallback)
			require.Equal(t, int64(9), out.ProfileID)
			require.Zero(t, out.RuleID)
			require.NotEmpty(t, out.ModelInputDigest)
			require.NotEmpty(t, out.ConfigDigest)
			require.Contains(t, out.Message, "[模型] 模型审批失败")
			require.ErrorIs(t, requestCtx.Err(), context.Canceled)
			if action == "ask" {
				require.True(t, out.TimeoutEnabled)
				require.Equal(t, 42, out.TimeoutSeconds)
				require.Equal(t, "allow", out.TimeoutAction)
			}
		})
	}
}

func TestJudgeClientGatesAndInvalidInput(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		enabled, ready, handled bool
		input                   string
	}{
		{name: "disabled", input: `{}`},
		{name: "not wired", enabled: true, input: `{}`},
		{name: "invalid input", enabled: true, ready: true, handled: true, input: `{`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			models := mockclient.NewMockReviewClient(t)
			settings := judgeSettings(t, tc.enabled, nil)
			if tc.enabled {
				models.EXPECT().Ready().Return(tc.ready).Once()
			}
			out, handled := (&engine{models: models, settings: settings}).Judge(t.Context(), "Read", json.RawMessage(tc.input))
			require.Equal(t, tc.handled, handled)
			if handled {
				require.Equal(t, "ask", out.Action)
				require.True(t, out.ModelFallback)
				require.Empty(t, out.ModelInput)
			}
		})
	}
}

func TestJudgeClientVerdictAndParentCancellation(t *testing.T) {
	for _, reply := range []string{reviewReply, "invalid JSON"} {
		t.Run(reply, func(t *testing.T) {
			profiles := mockdb.NewMockLLMStore(t)
			models := mockclient.NewMockReviewClient(t)
			settings := judgeSettings(t, true, nil)
			models.EXPECT().Ready().Return(true).Once()
			profiles.EXPECT().ActiveProfile().Return(&db.LLMProfile{ID: 7}, nil).Once()
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			models.EXPECT().Complete(mock.Anything, int64(7), mock.Anything, mock.Anything).RunAndReturn(func(ctx context.Context, _ int64, _ string, _ dto.InterceptReviewInput) (string, error) {
				require.ErrorIs(t, ctx.Err(), context.Canceled)
				return reply, nil
			}).Once()
			out, handled := (&engine{profiles: profiles, models: models, settings: settings}).Judge(ctx, "Read", json.RawMessage(`{}`))
			require.True(t, handled)
			require.Equal(t, int64(7), out.ProfileID)
			if reply == reviewReply {
				require.Equal(t, "deny", out.Action)
				require.False(t, out.ModelFallback)
			} else {
				require.Equal(t, "allow", out.Action)
				require.True(t, out.ModelFallback)
			}
		})
	}
}
