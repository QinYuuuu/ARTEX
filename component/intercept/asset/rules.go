package asset

import (
	"context"
	"fmt"
	"net"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
)

func (s *service) ListRules(ctx context.Context) ([]dto.AssetInterceptRule, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	rows, err := s.global.List(ctx)
	if err != nil {
		return nil, err
	}
	return ruleValues(rows), nil
}

func ruleValues(rows []db.AssetInterceptRule) []dto.AssetInterceptRule {
	out := make([]dto.AssetInterceptRule, 0, len(rows))
	for _, row := range rows {
		out = append(out, dto.AssetInterceptRule(row))
	}
	return out
}

func assetRuleRecord(in dto.AssetInterceptRuleInput) db.AssetInterceptRule {
	return db.AssetInterceptRule{Enabled: in.Enabled, Kind: in.Kind, Pattern: in.Pattern, Note: in.Note}
}

func (s *service) CreateRule(ctx context.Context, in dto.AssetInterceptRuleInput) (dto.AssetInterceptRule, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.AssetInterceptRule{}, err
	}
	in, err := NormalizeRule(in)
	if err != nil {
		return dto.AssetInterceptRule{}, err
	}
	row, err := s.global.Create(ctx, assetRuleRecord(in))
	return dto.AssetInterceptRule(row), err
}

func (s *service) UpdateRule(ctx context.Context, id int64, in dto.AssetInterceptRuleInput) (dto.AssetInterceptRule, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.AssetInterceptRule{}, err
	}
	in, err := NormalizeRule(in)
	if err != nil {
		return dto.AssetInterceptRule{}, err
	}
	row, err := s.global.Update(ctx, id, assetRuleRecord(in))
	return dto.AssetInterceptRule(row), err
}

func (s *service) DeleteRule(ctx context.Context, id int64) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	return s.global.Delete(ctx, id)
}

func (s *service) ToggleRule(ctx context.Context, id int64, enabled bool) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	return s.global.Toggle(ctx, id, enabled)
}

// NormalizeRule validates global and task rules and trims pattern whitespace.
func NormalizeRule(in dto.AssetInterceptRuleInput) (dto.AssetInterceptRuleInput, error) {
	in.Pattern = strings.TrimSpace(in.Pattern)
	if in.Pattern == "" {
		return in, apperrors.New(apperrors.Invalid, "pattern 不能为空")
	}
	switch in.Kind {
	case "exact_domain", "exact_url", "fuzzy_domain", "fuzzy_ip", "fuzzy_url":
	case "exact_ip":
		if net.ParseIP(in.Pattern) == nil {
			return in, apperrors.New(apperrors.Invalid, fmt.Sprintf("exact_ip 不是有效 IP 地址：%s", in.Pattern))
		}
	case "cidr":
		if _, _, err := net.ParseCIDR(in.Pattern); err != nil {
			return in, apperrors.New(apperrors.Invalid, fmt.Sprintf("cidr 不是有效网段（形如 192.168.0.0/16）：%s", in.Pattern))
		}
	default:
		return in, apperrors.New(apperrors.Invalid, fmt.Sprintf("kind 无效：%s", in.Kind))
	}
	return in, nil
}
