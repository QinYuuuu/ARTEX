package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net"
	"strings"

	"github.com/uptrace/bun"
)

// RecomputeAttribution rebuilds only scope-derived ownership. Explicit links
// remain intact. Each pass considers only the assets still without an owner.
func (s *companyStoreImpl) RecomputeAttribution() error {
	return withCompanyScopeLock(s.core, recomputeAttributionTx)
}

func recomputeAttributionTx(ctx context.Context, tx bun.IDB) error {
	_, err := tx.NewUpdate().Table("assets").
		Set("company_id = NULL").
		Where("company_source = 'scope'").Exec(ctx)
	if err != nil {
		return err
	}

	// Each pass breaks equal-specificity ties by the lowest company ID.
	matches := func() *bun.SelectQuery {
		return tx.NewSelect().TableExpr("assets AS a").
			DistinctOn("a.id").
			ColumnExpr("a.id AS asset_id").Column("cs.company_id").
			Where("a.company_id IS NULL").Order("a.id")
	}
	apply := func(q *bun.SelectQuery) error {
		_, err := tx.NewUpdate().
			With("matched", q.Order("cs.company_id")).
			TableExpr("assets AS a").Table("matched").
			Set("company_id = matched.company_id").Set("company_source = 'scope'").
			Where("a.id = matched.asset_id").Exec(ctx)
		return err
	}
	domains := matches().
		Join("JOIN company_scope AS cs ON cs.kind = 'domain' AND a.root_domain = cs.domain").
		Where("a.type IN ('root_domain','subdomain','service','endpoint')").
		Where("a.root_domain IS NOT NULL").
		OrderExpr("length(cs.domain) DESC")
	if err := apply(domains); err != nil {
		return err
	}

	networks := matches().
		Join("JOIN company_scope AS cs ON cs.kind IN ('ip','cidr') AND cs.net >>= try_inet(a.ip)").
		Where("a.type IN ('ip','subdomain','service','endpoint')").
		Where("a.ip IS NOT NULL").
		OrderExpr("masklen(cs.net) DESC")
	if err := apply(networks); err != nil {
		return err
	}

	icps := matches().
		Join("JOIN company_scope AS cs").JoinOn("cs.kind = 'icp'").
		JoinOn(`lower(regexp_replace(COALESCE(a.icp,''), '[[:space:]]+', '', 'g')) = cs.value
			OR lower(regexp_replace(COALESCE(a.app_icp,''), '[[:space:]]+', '', 'g')) = cs.value`).
		Where("COALESCE(a.icp,'') <> '' OR COALESCE(a.app_icp,'') <> ''")
	if err := apply(icps); err != nil {
		return err
	}

	warning, err := malformedIPAssetWarning(ctx, tx)
	if err != nil {
		return err
	}
	if warning != "" {
		log.Printf("[assets] %s", warning)
	}
	return nil
}

const malformedIPAssetsSampled = 5

// MalformedIPAssetWarning also runs outside the mutation when the API needs
// to report malformed addresses independently of the scope write result.
func (s *companyStoreImpl) MalformedIPAssetWarning() (string, error) {
	return malformedIPAssetWarning(context.Background(), s.core)
}

func malformedIPAssetWarning(ctx context.Context, core bun.IDB) (string, error) {
	var rows []struct {
		ID    int64
		IP    string
		Total int
	}
	err := core.NewSelect().Table("assets").
		Column("id", "ip").ColumnExpr("count(*) OVER () AS total").
		Where("ip IS NOT NULL AND ip <> '' AND try_inet(ip) IS NULL").
		Where("type IN ('ip','subdomain','service','endpoint')").
		Order("id").Limit(malformedIPAssetsSampled).Scan(ctx, &rows)
	if err != nil || len(rows) == 0 {
		return "", err
	}
	total := rows[0].Total
	samples := make([]string, len(rows))
	for i, row := range rows {
		samples[i] = fmt.Sprintf("#%d %s", row.ID, row.IP)
	}
	warning := fmt.Sprintf(
		"%d 条资产的 ip 字段不是合法 IP，已跳过 IP/CIDR 范围匹配（这些资产不会被网段规则归属到企业）：%s",
		total, strings.Join(samples, "、"),
	)
	if total > len(samples) {
		warning += fmt.Sprintf(" 等 %d 条", total)
	}
	return warning, nil
}

func (s *companyStoreImpl) ResolveCompany(rootDomain, ipStr string) (*int64, error) {
	return s.ResolveCompanyWithICP(rootDomain, ipStr, "")
}

func (s *companyStoreImpl) ResolveCompanyWithICP(rootDomain, ipStr, icp string) (*int64, error) {
	lookup := func(predicate, value, order string) (*int64, error) {
		if err := postgresTextError(value); err != nil {
			return nil, err
		}
		q := s.core.NewSelect().Table("company_scope").Column("company_id").
			Where(predicate, value).Limit(1)
		if order != "" {
			q.OrderExpr(order)
		}
		var id int64
		err := q.Order("company_id").Scan(context.Background(), &id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return &id, nil
	}
	if rootDomain != "" {
		id, err := lookup("kind = 'domain' AND domain = ?", rootDomain, "length(domain) DESC")
		if err != nil || id != nil {
			return id, err
		}
	}
	if net.ParseIP(ipStr) != nil {
		id, err := lookup("kind IN ('ip','cidr') AND net >>= ?::inet", ipStr, "masklen(net) DESC")
		if err != nil || id != nil {
			return id, err
		}
	}
	if normalized := NormalizeICP(icp); normalized != "" {
		return lookup("kind = 'icp' AND value = ?", normalized, "")
	}
	return nil, nil
}
