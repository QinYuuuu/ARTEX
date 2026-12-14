package db

import (
	"context"
	"fmt"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/uptrace/bun"
)

func (s *companyStoreImpl) selectScope() *bun.SelectQuery {
	return s.core.NewSelect().Table("company_scope").
		Column("id", "company_id", "kind", "raw").
		ColumnExpr("COALESCE(domain, '') AS domain").
		ColumnExpr("COALESCE(net::text, '') AS net").
		ColumnExpr("COALESCE(value, '') AS value").
		ColumnExpr("COALESCE(reason, '') AS reason").
		Order("id")
}

func (s *companyStoreImpl) GetScope(companyID int64) ([]ScopeRule, error) {
	out := []ScopeRule{}
	err := s.selectScope().Where("company_id = ?", companyID).Scan(context.Background(), &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func lockCompanyScopeMutation(ctx context.Context, tx bun.IDB) error {
	_, err := tx.NewSelect().ColumnExpr("pg_advisory_xact_lock(?)", companyScopeMutationLock).Exec(ctx)
	return err
}

// Company edits and asset writes must serialize before resolving any ownership.
func withCompanyScopeLock(core bun.IDB, fn func(context.Context, bun.IDB) error) error {
	return withAssetTx(core, func(ctx context.Context, tx bun.IDB) error {
		if err := lockCompanyScopeMutation(ctx, tx); err != nil {
			return err
		}
		return fn(ctx, tx)
	})
}

func (s *companyStoreImpl) AddScope(companyID int64, rules []dto.ParsedScope, reason string) (added, skipped int, err error) {
	return s.writeScope(companyID, rules, reason, false)
}

func (s *companyStoreImpl) ReplaceScope(companyID int64, rules []dto.ParsedScope, reason string) (int, error) {
	added, _, err := s.writeScope(companyID, rules, reason, true)
	return added, err
}

func (s *companyStoreImpl) writeScope(companyID int64, rules []dto.ParsedScope, reason string, replace bool) (added, skipped int, err error) {
	err = withCompanyScopeLock(s.core, func(ctx context.Context, tx bun.IDB) error {
		exists, err := tx.NewSelect().Table("companies").Where("id = ?", companyID).Exists(ctx)
		if err != nil {
			return err
		}
		if !exists {
			return ErrCompanyNotFound
		}
		if replace {
			if _, err := tx.NewDelete().Table("company_scope").Where("company_id = ?", companyID).Exec(ctx); err != nil {
				return err
			}
		}
		var rebuild bool
		added, skipped, rebuild, err = insertScopeRulesTx(ctx, tx, companyID, rules, reason)
		if err != nil {
			return err
		}
		// Even an empty replacement can remove a previous ownership match.
		if replace || rebuild {
			if err := recomputeAttributionTx(ctx, tx); err != nil {
				return fmt.Errorf("重新计算企业归属失败: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	return added, skipped, nil
}

func insertScopeRulesTx(ctx context.Context, tx bun.IDB, companyID int64, rules []dto.ParsedScope, reason string) (
	added, skipped int, needsAttribution bool, err error,
) {
	for _, rule := range rules {
		inserted, err := insertScopeRuleTx(ctx, tx, companyID, rule, reason)
		if err != nil {
			return 0, 0, false, err
		}
		if !inserted {
			skipped++
			continue
		}
		added++
		needsAttribution = needsAttribution || rule.Kind != "keyword"
	}
	return added, skipped, needsAttribution, nil
}

// Keep the original conflict targets so unrelated constraint failures abort
// the transaction instead of being counted as duplicates.
func insertScopeRuleTx(ctx context.Context, tx bun.IDB, companyID int64, rule dto.ParsedScope, reason string) (bool, error) {
	values := map[string]any{"company_id": companyID, "kind": rule.Kind, "raw": rule.Raw, "reason": reason}
	var conflict, payload string
	switch rule.Kind {
	case "domain":
		payload = rule.Domain
		values["domain"] = payload
		conflict = "CONFLICT ON CONSTRAINT uq_sv2_domain DO NOTHING"
	case "ip", "cidr":
		payload = rule.Net
		values["net"] = payload
		conflict = "CONFLICT ON CONSTRAINT uq_sv2_net DO NOTHING"
	case "icp", "keyword":
		payload = rule.Value
		values["value"] = payload
		conflict = "CONFLICT (company_id, kind, value) WHERE kind IN ('icp','keyword') DO NOTHING"
	default:
		return false, fmt.Errorf("unsupported company scope kind %q", rule.Kind)
	}
	if err := postgresTextError(payload, rule.Raw, reason); err != nil {
		return false, err
	}
	res, err := tx.NewInsert().Table("company_scope").Model(&values).On(conflict).Exec(ctx)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
