// Package siderequest constructs the side-request component from configuration.
package siderequest

import (
	"context"
	"fmt"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/chatmentions"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

type service struct {
	executor      executor
	runs          *sideruntime.State
	mentions      component.ChatMentions
	store         db.SideRequestStore
	conversations db.ConversationStore
	tasks         db.TaskStore
	registry      taskruntime.TaskRegistry
	queries       taskruntime.TaskReader
	nodes         func(int64) db.ExplorationNodeStore
}

// New borrows the initialized database, model resources and run state.
func New(cfg *config.Config) (component.SideRequest, error) {
	requests, err := sideruntime.Lookup(cfg)
	if err != nil {
		return nil, fmt.Errorf("create side request component: %w", err)
	}
	queries, err := taskruntime.LookupQueries(cfg)
	if err != nil {
		return nil, fmt.Errorf("create side request component: %w", err)
	}
	mentions, err := chatmentions.New(cfg)
	if err != nil {
		return nil, fmt.Errorf("create side request component: %w", err)
	}
	models, err := llmruntime.Lookup(cfg)
	if err != nil {
		return nil, fmt.Errorf("create side request component: %w", err)
	}
	store := db.NewSideRequestStore()
	return &service{
		executor: &execution{store: store, models: models, outputTokens: cfg.SideRequestOutputTokens}, runs: requests, mentions: mentions, store: store,
		conversations: db.NewConversationStore(), tasks: db.NewTaskStore(),
		registry: queries.Registry(), queries: queries,
		nodes: db.NewExplorationNodeStore,
	}, nil
}

func (s *service) Request(ctx context.Context, id string) (*dto.SideRequest, error) {
	if s.store == nil {
		return nil, apperrors.New(apperrors.Unavailable, "旁路服务不可用")
	}
	return s.store.Request(ctx, id)
}
