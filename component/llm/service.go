// Package llm owns model configuration and call-history management use cases.
package llm

import (
	"context"
	"fmt"

	llmclient "github.com/Autumn-27/artex/builder/llm/client"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacy "github.com/Autumn-27/artex/internal/compat/llm"
	"github.com/Autumn-27/artex/internal/llmruntime"
)

type service struct {
	store    db.LLMStore
	settings db.SettingsStore
	runtime  legacy.Runtime
	models   modelState
	client   llmclient.Client
}

// modelState is the shared model state used by configuration and status queries.
type modelState interface {
	HealthSnapshot() map[int64]dto.LLMHealthState
	ResetHealth(int64)
	ApplyRetryPolicy()
}

func New(cfg *config.Config) (component.LLM, error) {
	runtime, err := legacy.Get(cfg)
	if err != nil {
		return nil, fmt.Errorf("create LLM component: %w", err)
	}
	models, err := llmruntime.Lookup(cfg)
	if err != nil {
		return nil, fmt.Errorf("create LLM component: %w", err)
	}
	return &service{store: db.NewLLMStore(), settings: db.NewSettingsStore(), runtime: runtime, models: models, client: llmclient.New()}, nil
}

func (s *service) Ready(context.Context) error {
	if s.store == nil {
		return apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	return nil
}
