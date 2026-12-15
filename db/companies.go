package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

// =====================================================================
// 公司主体层
// =====================================================================

// Company is a row in the companies table.
type Company struct {
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	NKey      string  `bun:"nkey" json:"nkey"`
	Logo      *string `json:"logo,omitempty"`
	CreatedAt string  `json:"created_at"`
	UpdatedAt string  `json:"updated_at"`
}

// CompanyWithScope extends Company with its scope rules and asset count.
type CompanyWithScope struct {
	Company
	Scope      []ScopeRule `bun:"-" json:"scope"`
	AssetCount int         `json:"asset_count"`
}

// ScopeRule is one company_scope row.
type ScopeRule struct {
	ID        int64  `json:"id"`
	CompanyID int64  `json:"company_id"`
	Kind      string `json:"kind"`
	Domain    string `json:"domain,omitempty"`
	Net       string `json:"net,omitempty"`
	Value     string `json:"value,omitempty"`
	Raw       string `json:"raw"`
	Reason    string `json:"reason,omitempty"`
}

// CompanyStore operates on the companies + company_scope tables.
type CompanyStore interface {
	UpsertCompany(name, logo string) (id int64, created bool, err error)
	CreateCompanyWithScope(name, logo string, rules []dto.ParsedScope, reason string) (id int64, added, skipped int, err error)
	GetCompany(id int64) (*Company, error)
	GetCompanyByName(name string) (*Company, error)
	UpsertByName(name string) (int64, error)
	DeleteCompany(id int64) error
	DeleteCompanyWithAssets(id int64, deleteAssets bool) (assetsDeleted int64, err error)
	ListCompanies() ([]*CompanyWithScope, error)
	GetScope(companyID int64) ([]ScopeRule, error)
	AddScope(companyID int64, rules []dto.ParsedScope, reason string) (added, skipped int, err error)
	ReplaceScope(companyID int64, rules []dto.ParsedScope, reason string) (added int, err error)
	RecomputeAttribution() error
	MalformedIPAssetWarning() (string, error)
	ResolveCompany(rootDomain, ipStr string) (*int64, error)
	ResolveCompanyWithICP(rootDomain, ipStr, icp string) (*int64, error)
}

type companyStoreImpl struct{ db *DB }

var _ CompanyStore = (*companyStoreImpl)(nil)

func NewCompanyStore() CompanyStore { return NewCompanyStoreWithDB(GetDB()) }

// NewCompanyStoreWithDB borrows the owner's pool; the store never closes it.
func NewCompanyStoreWithDB(pg *DB) CompanyStore {
	if pg == nil {
		return nil
	}
	return &companyStoreImpl{db: pg}
}

var (
	ErrCompanyNameConflict = errors.New("company name already exists")
	ErrCompanyNotFound     = errors.New("company not found")
)

// Scope writes rebuild derived asset ownership globally, so serialize them to
// ensure the committed attribution always reflects the latest committed rules.
// This key is reserved for company mutations; 7337741001 is the schema lock and
// 7337741002 is the cross-package test-suite lock.
const companyScopeMutationLock int64 = 7337741003

// companyNKey normalises a company name: lowercase + trim + collapse whitespace.
func companyNKey(name string) string {
	return strings.Join(strings.Fields(strings.ToLower(name)), " ")
}

func companyInsert(core bun.IDB, name, logo string) (*bun.InsertQuery, error) {
	if err := postgresTextError(name, logo); err != nil {
		return nil, err
	}
	values := map[string]any{"name": name, "nkey": companyNKey(name), "logo": nil}
	if logo != "" {
		values["logo"] = logo
	}
	return core.NewInsert().Table("companies").Model(&values), nil
}

// UpsertCompany preserves the previous logo when no logo is supplied.
func (s *companyStoreImpl) UpsertCompany(name, logo string) (id int64, created bool, err error) {
	insert, err := companyInsert(s.db.Core, name, logo)
	if err != nil {
		return 0, false, err
	}
	err = insert.On("CONFLICT (nkey) DO UPDATE").
		Set("name = EXCLUDED.name").
		Set("logo = COALESCE(EXCLUDED.logo, companies.logo)").
		Set("updated_at = now()").
		Returning("id, xmax = 0").
		Scan(context.Background(), &id, &created)
	return id, created, err
}

func (s *companyStoreImpl) UpsertByName(name string) (int64, error) {
	id, _, err := s.UpsertCompany(name, "")
	return id, err
}

// CreateCompanyWithScope commits the new company, initial rules and attribution together.
func (s *companyStoreImpl) CreateCompanyWithScope(name, logo string, rules []dto.ParsedScope, reason string) (id int64, added, skipped int, err error) {
	err = withCompanyScopeLock(s.db, func(ctx context.Context, tx bun.IDB) error {
		insert, err := companyInsert(tx, name, logo)
		if err != nil {
			return err
		}
		err = insert.On("CONFLICT (nkey) DO NOTHING").Returning("id").Scan(ctx, &id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrCompanyNameConflict
		}
		if err != nil {
			return err
		}
		var rebuild bool
		added, skipped, rebuild, err = insertScopeRulesTx(ctx, tx, id, rules, reason)
		if err != nil || !rebuild {
			return err
		}
		return recomputeAttributionTx(ctx, tx)
	})
	if err != nil {
		return 0, 0, 0, err
	}
	return id, added, skipped, nil
}

// Keep PostgreSQL's timestamp text format for the existing API.
func (s *companyStoreImpl) selectCompanies() *bun.SelectQuery {
	return s.db.Core.NewSelect().TableExpr("companies AS c").
		Column("c.id", "c.name", "c.nkey", "c.logo").
		ColumnExpr("c.created_at::text AS created_at, c.updated_at::text AS updated_at")
}

func fetchCompany(q *bun.SelectQuery) (*Company, error) {
	c := new(Company)
	err := q.Scan(context.Background(), c)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

func (s *companyStoreImpl) GetCompany(id int64) (*Company, error) {
	return fetchCompany(s.selectCompanies().Where("c.id = ?", id))
}

func (s *companyStoreImpl) GetCompanyByName(name string) (*Company, error) {
	if err := postgresTextError(name); err != nil {
		return nil, err
	}
	return fetchCompany(s.selectCompanies().Where("c.nkey = ?", companyNKey(name)))
}

func (s *companyStoreImpl) DeleteCompany(id int64) error {
	_, err := s.DeleteCompanyWithAssets(id, false)
	return err
}

// Removing the company detaches explicit links through the foreign key.
// Recompute their fallback ownership before releasing the scope lock.
func (s *companyStoreImpl) DeleteCompanyWithAssets(id int64, deleteAssets bool) (assetsDeleted int64, err error) {
	err = withCompanyScopeLock(s.db, func(ctx context.Context, tx bun.IDB) error {
		if deleteAssets {
			res, err := tx.NewDelete().Table("assets").Where("company_id = ?", id).Exec(ctx)
			if err != nil {
				return err
			}
			assetsDeleted, err = res.RowsAffected()
			if err != nil {
				return err
			}
		}
		res, err := tx.NewDelete().Table("companies").Where("id = ?", id).Exec(ctx)
		if err != nil {
			return err
		}
		deleted, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if deleted == 0 {
			return ErrCompanyNotFound
		}
		return recomputeAttributionTx(ctx, tx)
	})
	if err != nil {
		return 0, err
	}
	return assetsDeleted, nil
}

// ListCompanies reads scope in one batch, keeping asset counts independent
// of the number of rules and preserving each company's rule order.
func (s *companyStoreImpl) ListCompanies() ([]*CompanyWithScope, error) {
	ctx := context.Background()
	var companies []*CompanyWithScope
	err := s.selectCompanies().
		ColumnExpr("count(DISTINCT a.id) AS asset_count").
		Join("LEFT JOIN assets AS a ON a.company_id = c.id").
		Group("c.id").Order("c.name").
		Scan(ctx, &companies)
	if err != nil || len(companies) == 0 {
		return nil, err
	}

	ids := make([]int64, len(companies))
	byID := make(map[int64]*CompanyWithScope, len(companies))
	for i, c := range companies {
		ids[i] = c.ID
		byID[c.ID] = c
		c.Scope = []ScopeRule{}
	}
	var rules []ScopeRule
	err = s.selectScope().Where("company_id = ANY(?::bigint[])", pgdialect.Array(ids)).Scan(ctx, &rules)
	if err != nil {
		return nil, err
	}
	for _, rule := range rules {
		c := byID[rule.CompanyID]
		c.Scope = append(c.Scope, rule)
	}
	return companies, nil
}

func (s *companyStoreImpl) selectScope() *bun.SelectQuery {
	return s.db.Core.NewSelect().Table("company_scope").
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
func withCompanyScopeLock(db *DB, fn func(context.Context, bun.IDB) error) error {
	return db.RunInTx(context.Background(), func(ctx context.Context, tx Operator) error {
		if err := lockCompanyScopeMutation(ctx, tx.Core); err != nil {
			return err
		}
		return fn(ctx, tx.Core)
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
	err = withCompanyScopeLock(s.db, func(ctx context.Context, tx bun.IDB) error {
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

// RecomputeAttribution rebuilds only scope-derived ownership. Explicit links
// remain intact. Each pass considers only the assets still without an owner.
func (s *companyStoreImpl) RecomputeAttribution() error {
	return withCompanyScopeLock(s.db, recomputeAttributionTx)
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
	return malformedIPAssetWarning(context.Background(), s.db.Core)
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
	return resolveCompanyWithICP(context.Background(), s.db.Core, rootDomain, ipStr, icp)
}

// Asset writes must resolve ownership on the executor holding the scope lock.
func resolveCompanyWithICP(ctx context.Context, core bun.IDB, rootDomain, ipStr, icp string) (*int64, error) {
	lookup := func(predicate, value, order string) (*int64, error) {
		if err := postgresTextError(value); err != nil {
			return nil, err
		}
		q := core.NewSelect().Table("company_scope").Column("company_id").
			Where(predicate, value).Limit(1)
		if order != "" {
			q.OrderExpr(order)
		}
		var id int64
		err := q.Order("company_id").Scan(ctx, &id)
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
