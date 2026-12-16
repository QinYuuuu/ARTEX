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
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

type service struct {
	runs          sideruntime.Runtime
	mentions      component.ChatMentions
	store         db.SideRequestStore
	conversations db.ConversationStore
	tasks         db.TaskStore
	registry      taskruntime.Registry
	nodes         db.ExplorationNodeStore
}

// New borrows the initialized database and shared run state.
func New(cfg *config.Config) (component.SideRequest, error) {
	requests, err := sideruntime.Lookup(cfg)
	if err != nil {
		return nil, fmt.Errorf("create side request component: %w", err)
	}
	registry, err := taskruntime.Lookup(cfg)
	if err != nil {
		return nil, fmt.Errorf("create side request component: %w", err)
	}
	mentions, err := chatmentions.New(cfg)
	if err != nil {
		return nil, fmt.Errorf("create side request component: %w", err)
	}
	store := db.NewSideRequestStore()
	return &service{
		runs: requests, mentions: mentions, store: store,
		conversations: db.NewConversationStore(), tasks: db.NewTaskStore(),
		registry: registry,
		nodes:    db.NewExplorationNodeStore(),
	}, nil
}

func (s *service) Request(ctx context.Context, id string) (*dto.SideRequest, error) {
	if s.store == nil {
		return nil, apperrors.New(apperrors.Unavailable, "旁路服务不可用")
	}
	return s.store.Request(ctx, id)
}
