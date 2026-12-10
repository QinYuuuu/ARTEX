package intercept

import (
	"context"
	"fmt"
	"net"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
)

type assetRules struct{ store db.AssetInterceptStore }

// NewAssetRules only borrows the initialized pool; it creates no approval engine,
// model client or background work. Asset rules are read directly from storage.
func NewAssetRules(cfg *config.Config) (component.AssetIntercept, error) {
	pg, err := legacydb.Get(cfg)
	if err != nil {
		return nil, err
	}
	return &assetRules{store: db.NewAssetInterceptStoreWithDB(pg)}, nil
}

func (s *assetRules) Ready(context.Context) error {
	if s.store == nil {
		return apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	return nil
}

func (s *assetRules) ListRules(ctx context.Context) ([]dto.AssetInterceptRule, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	rows, err := s.store.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]dto.AssetInterceptRule, 0, len(rows))
	for _, row := range rows {
		out = append(out, dto.AssetInterceptRule(row))
	}
	return out, nil
}

func assetRuleRecord(in dto.AssetInterceptRuleInput) db.AssetInterceptRule {
	return db.AssetInterceptRule{Enabled: in.Enabled, Kind: in.Kind, Pattern: in.Pattern, Note: in.Note}
}

func (s *assetRules) CreateRule(ctx context.Context, in dto.AssetInterceptRuleInput) (dto.AssetInterceptRule, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.AssetInterceptRule{}, err
	}
	in, err := NormalizeAssetRule(in)
	if err != nil {
		return dto.AssetInterceptRule{}, err
	}
	row, err := s.store.Create(ctx, assetRuleRecord(in))
	return dto.AssetInterceptRule(row), err
}

func (s *assetRules) UpdateRule(ctx context.Context, id int64, in dto.AssetInterceptRuleInput) (dto.AssetInterceptRule, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.AssetInterceptRule{}, err
	}
	in, err := NormalizeAssetRule(in)
	if err != nil {
		return dto.AssetInterceptRule{}, err
	}
	row, err := s.store.Update(ctx, id, assetRuleRecord(in))
	return dto.AssetInterceptRule(row), err
}

func (s *assetRules) DeleteRule(ctx context.Context, id int64) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	return s.store.Delete(ctx, id)
}

func (s *assetRules) ToggleRule(ctx context.Context, id int64, enabled bool) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	return s.store.Toggle(ctx, id, enabled)
}

// NormalizeAssetRule is also used by task-level rules during migration. It is
// the sole kind/pattern validator; only pattern whitespace is normalized.
func NormalizeAssetRule(in dto.AssetInterceptRuleInput) (dto.AssetInterceptRuleInput, error) {
	in.Pattern = strings.TrimSpace(in.Pattern)
	if in.Pattern == "" {
		return in, invalid("pattern 不能为空")
	}
	switch in.Kind {
	case "exact_domain", "exact_url", "fuzzy_domain", "fuzzy_ip", "fuzzy_url":
	case "exact_ip":
		if net.ParseIP(in.Pattern) == nil {
			return in, invalid(fmt.Sprintf("exact_ip 不是有效 IP 地址：%s", in.Pattern))
		}
	case "cidr":
		if _, _, err := net.ParseCIDR(in.Pattern); err != nil {
			return in, invalid(fmt.Sprintf("cidr 不是有效网段（形如 192.168.0.0/16）：%s", in.Pattern))
		}
	default:
		return in, invalid(fmt.Sprintf("kind 无效：%s", in.Kind))
	}
	return in, nil
}
