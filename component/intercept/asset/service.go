// Package asset manages global and task-level asset rules and checks asset scope for agent tools.
package asset

import (
	"context"

	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/db"
)

type service struct {
	global db.AssetInterceptStore
	assets db.AssetStore
}

// New borrows the shared database without starting the tool approval engine.
func New() component.AssetIntercept {
	pg := db.GetDB()
	return &service{
		global: db.NewAssetInterceptStoreWithDB(pg),
		assets: db.NewAssetStoreWithDB(pg),
	}
}

func (s *service) Ready(context.Context) error {
	if s.global == nil || s.assets == nil {
		return apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	return nil
}
