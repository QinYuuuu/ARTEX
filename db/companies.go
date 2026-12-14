package db

import (
	"context"
	"database/sql"
	"errors"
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

type companyStoreImpl struct{ core bun.IDB }

var _ CompanyStore = (*companyStoreImpl)(nil)

func NewCompanyStore() CompanyStore {
	pg := GetDB()
	if pg == nil {
		return nil
	}
	return NewCompanyStoreWithDB(pg)
}

// NewCompanyStoreWithDB borrows the owner's pool; the store never closes it.
func NewCompanyStoreWithDB(pg *DB) CompanyStore {
	if pg == nil {
		return nil
	}
	return &companyStoreImpl{core: pg.Core}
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

// Companies returns the company store.
func (d *DB) Companies() CompanyStore { return NewCompanyStoreWithDB(d) }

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
	insert, err := companyInsert(s.core, name, logo)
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
	err = withCompanyScopeLock(s.core, func(ctx context.Context, tx bun.IDB) error {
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
	return s.core.NewSelect().TableExpr("companies AS c").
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
	err = withCompanyScopeLock(s.core, func(ctx context.Context, tx bun.IDB) error {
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
