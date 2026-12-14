// Package company owns company validation, mutation orchestration and results.
package company

import (
	"context"
	"errors"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/assetscope"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

type companyRuntime interface {
	CommitCompanyDeletion(int64, func() (int64, error)) (int64, error)
}

type service struct {
	store   db.CompanyStore
	runtime companyRuntime
}

var _ component.Company = (*service)(nil)

func New(cfg *config.Config) (component.Company, error) {
	runtime, err := taskruntime.Lookup(cfg)
	if err != nil {
		return nil, err
	}
	s := &service{store: db.NewCompanyStore(), runtime: runtime}
	return s, nil
}

func (s *service) Ready(context.Context) error {
	if s.store == nil {
		return apperrors.New(apperrors.Unavailable, "database unavailable")
	}
	return nil
}

func classify(err error) error {
	switch {
	case errors.Is(err, db.ErrCompanyNameConflict):
		return apperrors.New(apperrors.Conflict, "企业名称已存在")
	case errors.Is(err, db.ErrCompanyNotFound):
		return apperrors.New(apperrors.NotFound, "company not found")
	}
	return err
}

func scopeRules(in []db.ScopeRule) []dto.CompanyScopeRule {
	if in == nil {
		return nil
	}
	out := make([]dto.CompanyScopeRule, len(in))
	for i, v := range in {
		out[i] = dto.CompanyScopeRule(v)
	}
	return out
}

func (s *service) List(ctx context.Context) ([]*dto.CompanyWithScope, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	rows, err := s.store.ListCompanies()
	if err != nil {
		return nil, err
	}
	var out []*dto.CompanyWithScope
	if rows != nil {
		out = make([]*dto.CompanyWithScope, len(rows))
		for i, row := range rows {
			if row != nil {
				out[i] = &dto.CompanyWithScope{Company: dto.Company(row.Company), Scope: scopeRules(row.Scope), AssetCount: row.AssetCount}
			}
		}
	}
	return out, nil
}

func (s *service) Get(ctx context.Context, id int64) (dto.CompanyDetail, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.CompanyDetail{}, err
	}
	row, err := s.store.GetCompany(id)
	if err != nil {
		return dto.CompanyDetail{}, err
	}
	if row == nil {
		return dto.CompanyDetail{}, classify(db.ErrCompanyNotFound)
	}
	scope, err := s.store.GetScope(id)
	if err != nil {
		return dto.CompanyDetail{}, err
	}
	return dto.CompanyDetail{Company: dto.Company(*row), Scope: scopeRules(scope)}, nil
}

func (s *service) Create(ctx context.Context, in dto.CompanyCreate) (dto.CompanyCreateResult, error) {
	var out dto.CompanyCreateResult
	if err := s.Ready(ctx); err != nil {
		return out, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return out, apperrors.New(apperrors.Invalid, "name required")
	}
	rules, invalid, err := assetscope.Company(in.Scope, false)
	if err != nil {
		return out, apperrors.New(apperrors.Invalid, err.Error())
	}
	out.Invalid, out.Errors = len(invalid), invalid
	out.ID, out.Added, out.Skipped, err = s.store.CreateCompanyWithScope(name, in.Logo, rules, "api")
	if err != nil {
		return dto.CompanyCreateResult{}, classify(err)
	}
	out.Created = true
	return out, nil
}

func (s *service) UpdateScope(ctx context.Context, id int64, in dto.CompanyScopeUpdate) (dto.CompanyScopeResult, error) {
	var out dto.CompanyScopeResult
	if err := s.Ready(ctx); err != nil {
		return out, err
	}
	rules, invalid, err := assetscope.Company(in.Scope, in.Reset)
	if err != nil {
		return out, apperrors.New(apperrors.Invalid, err.Error())
	}
	out.Invalid, out.Errors = len(invalid), invalid
	if in.Reset {
		out.Added, err = s.store.ReplaceScope(id, rules, in.Reason)
	} else {
		out.Added, out.Skipped, err = s.store.AddScope(id, rules, in.Reason)
	}
	if err != nil {
		return dto.CompanyScopeResult{}, classify(err)
	}
	// The write has committed; warning lookup failure cannot turn it into failure.
	if warning, err := s.store.MalformedIPAssetWarning(); err == nil && warning != "" {
		out.Warnings = []string{warning}
	}
	return out, nil
}

func (s *service) Delete(ctx context.Context, id int64, deleteAssets bool) (int64, error) {
	if err := s.Ready(ctx); err != nil {
		return 0, err
	}
	n, err := s.runtime.CommitCompanyDeletion(id, func() (int64, error) {
		return s.store.DeleteCompanyWithAssets(id, deleteAssets)
	})
	return n, classify(err)
}

func (s *service) Reattribute(ctx context.Context) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	return s.store.RecomputeAttribution()
}
