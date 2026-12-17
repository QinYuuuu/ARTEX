package llm

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
)

// ProfileHasAPIKey checks the saved key without constructing a provider or testing connectivity.
func ProfileHasAPIKey(store db.LLMStore, id int64) bool {
	if store == nil {
		return false
	}
	profile, err := store.ProfileByID(id)
	return err == nil && profile != nil && strings.TrimSpace(profile.APIKey) != ""
}

func llmProfileDTO(p *db.LLMProfile) dto.LLMProfile {
	return dto.LLMProfile{
		ID:               strconv.FormatInt(p.ID, 10),
		Name:             p.Name,
		Format:           p.Format,
		BaseURL:          p.BaseURL,
		Proxy:            p.Proxy,
		Model:            p.Model,
		APIKeyHint:       p.APIKeyHint,
		RatePerSecond:    p.RatePerSecond,
		RatePerMinute:    p.RatePerMinute,
		ContextWindowK:   p.ContextWindowK,
		ThinkingType:     p.ThinkingType,
		ReasoningEffort:  p.ReasoningEffort,
		IsDefault:        p.IsDefault,
		Priority:         p.Priority,
		PoolExclude:      p.PoolExclude,
		Streaming:        p.Streaming,
		MaxTokens:        p.MaxTokens,
		MaxTokensField:   p.MaxTokensField,
		SessionHeaderKey: p.SessionHeaderKey,
		Retry:            retryOverrideDTO(p.Retry),
	}
}

func llmProfileDTOs(in []*db.LLMProfile) []dto.LLMProfile {
	out := make([]dto.LLMProfile, 0, len(in))
	for _, p := range in {
		out = append(out, llmProfileDTO(p))
	}
	return out
}

func (s *service) Profiles(ctx context.Context) ([]dto.LLMProfile, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	rows, err := s.store.ListProfiles()
	if err != nil {
		return nil, err
	}
	return llmProfileDTOs(rows), nil
}

func (s *service) SaveProfile(ctx context.Context, in dto.LLMProfileInput) (int64, error) {
	if err := s.Ready(ctx); err != nil {
		return 0, err
	}
	p := db.LLMProfile{ID: in.ID, Name: in.Name, Format: in.Format, BaseURL: in.BaseURL, Proxy: in.Proxy,
		Model: in.Model, APIKey: in.APIKey, APIKeyHint: in.APIKeyHint, RatePerSecond: in.RatePerSecond, RatePerMinute: in.RatePerMinute,
		ContextWindowK: in.ContextWindowK, ThinkingType: in.ThinkingType, ReasoningEffort: in.ReasoningEffort, IsDefault: in.IsDefault,
		Priority: in.Priority, PoolExclude: in.PoolExclude, Streaming: in.Streaming == nil || *in.Streaming,
		MaxTokens: max(in.MaxTokens, 0), MaxTokensField: in.MaxTokensField, SessionHeaderKey: in.SessionHeaderKey, Retry: retryOverrideRecord(in.Retry)}
	if p.Format != "openai" || p.MaxTokensField != "max_completion_tokens" {
		p.MaxTokensField = ""
	}
	id, err := s.store.SaveProfile(&p)
	if err != nil {
		return 0, err
	}
	s.models.InvalidateProfiles()
	s.models.ReapplyActive()
	return id, nil
}

func (s *service) DeleteProfile(ctx context.Context, id int64) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	if err := s.store.DeleteProfileContext(ctx, id); err != nil {
		switch {
		case errors.Is(err, db.ErrActiveLLMProfileDelete):
			return apperrors.New(apperrors.Conflict, "当前激活的 LLM 配置不能删除，请先激活其他配置")
		case errors.Is(err, db.ErrLLMProfileReferencesChanged):
			return apperrors.New(apperrors.Conflict, "LLM 配置正在被任务或会话修改，请重试")
		case errors.Is(err, context.DeadlineExceeded):
			return apperrors.New(apperrors.Conflict, "等待 LLM 配置引用释放超时，请重试")
		case errors.Is(err, db.ErrLLMProfileNotFound):
			return apperrors.New(apperrors.NotFound, err.Error())
		default:
			return err
		}
	}
	s.models.InvalidateProfiles()
	s.models.ResetHealth(id)
	s.registry.RestoreAfterLLMProfileDelete()
	s.models.ReapplyActive()
	return nil
}

func (s *service) ActivateProfile(ctx context.Context, id int64) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	if err := s.store.SetActiveProfile(id); err != nil {
		return err
	}
	s.models.InvalidateProfiles()
	s.models.ReapplyActive()
	return nil
}

func (s *service) RetryPolicy(ctx context.Context) (dto.LLMRetryPolicy, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.LLMRetryPolicy{}, err
	}
	return retryPolicyDTO(s.store.LLMRetryPolicy()), nil
}

func (s *service) SaveRetryPolicy(ctx context.Context, p dto.LLMRetryPolicy) (dto.LLMRetryPolicy, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.LLMRetryPolicy{}, err
	}
	if err := s.store.SetLLMRetryPolicy(retryPolicyRecord(p)); err != nil {
		return dto.LLMRetryPolicy{}, err
	}
	s.models.ApplyRetryPolicy()
	s.models.InvalidateProfiles()
	s.models.ReapplyActive()
	return retryPolicyDTO(s.store.LLMRetryPolicy()), nil
}
