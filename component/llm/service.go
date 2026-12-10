// Package llm owns model configuration and call-history management use cases.
package llm

import (
	"context"
	"fmt"

	llmclient "github.com/Autumn-27/artex/builder/llm/client"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	legacy "github.com/Autumn-27/artex/internal/compat/llm"
)

type service struct {
	store   db.LLMStore
	runtime legacy.Runtime
	client  llmclient.Client
}

func New(cfg *config.Config) (component.LLM, error) {
	pg, err := legacydb.Get(cfg)
	if err != nil {
		return nil, fmt.Errorf("create LLM component: %w", err)
	}
	runtime, err := legacy.Get(cfg)
	if err != nil {
		return nil, fmt.Errorf("create LLM component: %w", err)
	}
	return &service{store: pg.LLM(), runtime: runtime, client: llmclient.New()}, nil
}

func (s *service) Ready(context.Context) error {
	if s.store == nil {
		return apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	return nil
}
