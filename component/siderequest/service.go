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
	legacy "github.com/Autumn-27/artex/internal/compat/siderequest"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

type service struct {
	legacy.Runtime
	runs          *sideruntime.State
	mentions      component.ChatMentions
	store         db.SideRequestStore
	conversations db.ConversationStore
	tasks         db.TaskStore
	registry      taskruntime.TaskRegistry
	queries       taskruntime.TaskReader
	explorations  func(int64) db.ExplorationStore
}

// New borrows the shared database and the remaining legacy runtime operations.
func New(cfg *config.Config) (component.SideRequest, error) {
	requests, err := legacy.Get(cfg)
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
	return &service{
		Runtime: requests, runs: requests.Runs(), mentions: mentions, store: db.NewSideRequestStore(),
		conversations: db.NewConversationStore(), tasks: db.NewTaskStore(),
		registry: queries.Registry(), queries: queries,
		explorations: db.NewExplorationStore,
	}, nil
}

func (s *service) Request(ctx context.Context, id string) (*dto.SideRequest, error) {
	if s.store == nil {
		return nil, apperrors.New(apperrors.Unavailable, "旁路服务不可用")
	}
	return s.store.Request(ctx, id)
}
