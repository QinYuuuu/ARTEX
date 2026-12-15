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
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

type service struct {
	store    db.LLMStore
	settings db.SettingsStore
	tasks    profileTasks
	models   llmruntime.ModelRuntime
	client   llmclient.Client
}

func New(cfg *config.Config) (component.LLM, error) {
	registry, err := taskruntime.Lookup(cfg)
	if err != nil {
		return nil, fmt.Errorf("create LLM component: %w", err)
	}
	models, err := llmruntime.LookupExecution(cfg)
	if err != nil {
		return nil, fmt.Errorf("create LLM component: %w", err)
	}
	return &service{
		store: db.NewLLMStore(), settings: db.NewSettingsStore(),
		tasks:  profileTasks{registry: registry, store: db.NewTaskStore(), nodes: db.NewExplorationNodeStore()},
		models: models, client: llmclient.New(),
	}, nil
}

func (s *service) Ready(context.Context) error {
	if s.store == nil {
		return apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	return nil
}
