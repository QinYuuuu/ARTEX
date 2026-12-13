package llm

import (
	"context"
	"fmt"
	"log"
	"strings"

	llmclient "github.com/Autumn-27/artex/builder/llm/client"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
)

func (s *service) Status(context.Context) (dto.LLMStatus, error) {
	c, _, on := s.models.Current()
	return dto.LLMStatus{Configured: on, Provider: c.Provider(), Model: c.Model, BaseURL: c.BaseURL, Proxy: c.Proxy,
		KeySet: c.APIKey != "", RatePerSecond: c.RatePerSecond, RatePerMinute: c.RatePerMinute,
		ContextWindowK: c.ContextWindowK, ThinkingType: c.ThinkingType, ReasoningEffort: c.ReasoningEffort}, nil
}

func (s *service) Configure(ctx context.Context, in dto.LLMConfigInput) (dto.LLMStatus, error) {
	c := llmclient.Normalize(dto.LLMConfig{Provider: in.Provider, Model: in.Model, BaseURL: in.BaseURL, APIKey: in.APIKey, Proxy: in.Proxy,
		RatePerSecond: in.RatePerSecond, RatePerMinute: in.RatePerMinute,
		ThinkingType: in.ThinkingType, ReasoningEffort: in.ReasoningEffort, Streaming: true})
	if in.ContextWindowK > 0 {
		c.ContextWindowK = min(in.ContextWindowK, 1000)
	}
	if c.APIKey == "" {
		current, _, _ := s.models.Current()
		c.APIKey = current.APIKey
	}
	if c.APIKey == "" {
		return dto.LLMStatus{}, apperrors.New(apperrors.Invalid, "api_key required")
	}
	if err := s.client.Validate(c); err != nil {
		return dto.LLMStatus{}, apperrors.New(apperrors.Invalid, "provider init failed: "+err.Error())
	}
	if err := s.saveConfig(ctx, c); err != nil {
		return dto.LLMStatus{}, fmt.Errorf("persist provider failed: %w", err)
	}
	s.models.InvalidateProfiles()
	_, name, ok := s.models.ActiveConfig()
	if !ok {
		return dto.LLMStatus{}, fmt.Errorf("saved provider is unavailable")
	}
	if err := s.models.Apply(llmruntime.ConfigFrom(c), name); err != nil {
		return dto.LLMStatus{}, apperrors.New(apperrors.Invalid, "provider init failed: "+err.Error())
	}
	log.Printf("[engine] LLM configured via UI: %s / %s", c.Provider, c.Model)
	return s.Status(ctx)
}

func (s *service) saveConfig(ctx context.Context, c dto.LLMConfig) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	// The legacy endpoint omits these options: retain them from the default profile.
	p := db.LLMProfile{Name: "default", Format: c.Provider, Model: c.Model, BaseURL: c.BaseURL, Proxy: c.Proxy,
		APIKey: c.APIKey, RatePerSecond: c.RatePerSecond, RatePerMinute: c.RatePerMinute,
		ContextWindowK: c.ContextWindowK, ThinkingType: c.ThinkingType, ReasoningEffort: c.ReasoningEffort, IsDefault: true, Streaming: true}
	if profiles, _ := s.store.ListProfiles(); profiles != nil {
		for _, old := range profiles {
			if old.Name == "default" {
				p.ID, p.Priority, p.PoolExclude, p.Streaming = old.ID, old.Priority, old.PoolExclude, old.Streaming
				p.MaxTokens, p.MaxTokensField, p.SessionHeaderKey, p.Retry = old.MaxTokens, old.MaxTokensField, old.SessionHeaderKey, old.Retry
				break
			}
		}
	}
	id, err := s.store.SaveProfile(&p)
	if err != nil {
		return err
	}
	return s.store.SetActiveProfile(id)
}

func (s *service) Test(ctx context.Context, in dto.LLMTestInput) (dto.LLMTestResult, error) {
	c := llmclient.Normalize(dto.LLMConfig{Provider: in.Provider, Model: in.Model, BaseURL: in.BaseURL, APIKey: in.APIKey, Proxy: in.Proxy,
		ThinkingType: in.ThinkingType, ReasoningEffort: in.ReasoningEffort, Streaming: in.Streaming == nil || *in.Streaming, SessionHeaderKey: in.SessionHeaderKey})
	if in.ProfileID != nil && (c.APIKey == "" || c.SessionHeaderKey == "") && s.store != nil {
		if p, err := s.store.ProfileByID(*in.ProfileID); err == nil && p != nil {
			if c.APIKey == "" {
				c.APIKey = p.APIKey
			}
			if c.SessionHeaderKey == "" {
				c.SessionHeaderKey = p.SessionHeaderKey
			}
		}
	}
	if c.APIKey == "" {
		current, _, _ := s.models.Current()
		c.APIKey = current.APIKey
	}
	if c.APIKey == "" {
		return dto.LLMTestResult{Error: "未提供 API Key"}, nil
	}
	// Connection probes retain the existing hard timeout and ignore retry overrides.
	latency, reply, err := s.client.Test(ctx, c)
	if err != nil {
		return dto.LLMTestResult{Error: err.Error()}, nil
	}
	ms := latency.Milliseconds()
	return dto.LLMTestResult{OK: true, LatencyMS: &ms, Model: c.Model, Reply: truncateReply(reply)}, nil
}

func truncateReply(s string) string {
	r := []rune(s)
	if len(r) <= 200 {
		return s
	}
	return string(r[:200]) + "…"
}

func (s *service) Models(ctx context.Context, in dto.LLMModelsInput) (dto.LLMModelsResult, error) {
	in.APIKey = strings.TrimSpace(in.APIKey)
	if in.APIKey == "" && in.ProfileID != nil && s.store != nil {
		if p, err := s.store.ProfileByID(*in.ProfileID); err == nil && p != nil {
			in.APIKey = p.APIKey
		}
	}
	if in.APIKey == "" {
		return dto.LLMModelsResult{Error: "未提供 API Key"}, nil
	}
	return s.client.Models(ctx, in), nil
}
