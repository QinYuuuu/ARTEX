// Package asset owns asset filtering, batch orchestration and result assembly.
package asset

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
)

const (
	defaultAssetPageSize = 50
	maxAssetPageSize     = 200
)

type service struct{ store db.AssetStore }

var _ component.Asset = (*service)(nil)

func New(cfg *config.Config) (component.Asset, error) {
	pg, err := legacydb.Get(cfg)
	if err != nil {
		return nil, err
	}
	s := &service{}
	if pg != nil {
		s.store = db.NewAssetStoreWithDB(pg)
	}
	return s, nil
}

func (s *service) Ready(context.Context) error {
	if s.store == nil {
		return apperrors.New(apperrors.Unavailable, "database unavailable")
	}
	return nil
}

func (s *service) List(ctx context.Context, in dto.AssetQuery) (dto.AssetPage, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.AssetPage{}, err
	}
	as := s.store
	typ, limit, offset := in.Type, in.Limit, in.Offset
	if limit <= 0 {
		limit = defaultAssetPageSize
	} else if limit > maxAssetPageSize {
		limit = maxAssetPageSize
	}
	if offset < 0 {
		offset = 0
	}
	assets := []*db.Asset{}
	var err error
	// total is the full match count ignoring limit/offset. Count first so an offset
	// beyond the last row can return an empty page without an expensive scan.
	total := 0

	if dsl := in.DSL; dsl != "" {
		if err := db.ValidateDSL(dsl); err != nil {
			return dto.AssetPage{}, apperrors.New(apperrors.Invalid, err.Error())
		}
		// task_id scopes the DSL search to a task's assets (the task detail
		// "测试资产" search); 0 means the global asset view.
		taskID := in.TaskID
		total, err = as.CountDSL(dsl, typ, taskID)
		if err == nil && offset < total {
			assets, err = as.QueryDSL(dsl, typ, taskID, limit, offset)
		}
	} else {
		companyID := in.CompanyID
		taskID := in.TaskID
		switch {
		case companyID > 0:
			total, err = as.CountByCompany(companyID, typ)
			if err == nil && offset < total {
				assets, err = as.QueryByCompany(companyID, typ, limit, offset)
			}
		case taskID > 0:
			total, err = as.CountByTask(taskID, typ)
			if err == nil && offset < total {
				assets, err = as.QueryByTask(taskID, typ, limit, offset)
			}
		default:
			if typ == "" {
				typ = "root_domain"
			}
			total, err = as.CountByType(typ)
			if err == nil && offset < total {
				assets, err = as.QueryByType(typ, limit, offset)
			}
		}
	}

	if err != nil {
		return dto.AssetPage{}, err
	}
	var items []*dto.Asset
	if assets != nil {
		items = make([]*dto.Asset, len(assets))
		for i, row := range assets {
			if row != nil {
				value := dto.Asset(*row)
				items[i] = &value
			}
		}
	}
	return dto.AssetPage{Count: len(items), Total: total, Assets: items}, nil
}

func (s *service) Counts(ctx context.Context, taskID int64) (map[string]int, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	if taskID > 0 {
		return s.store.CountsByTypeForTask(taskID)
	}
	return s.store.CountsByType()
}

func (s *service) Delete(ctx context.Context, ids []int64) (int64, error) {
	if err := s.Ready(ctx); err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, apperrors.New(apperrors.Invalid, "ids required")
	}
	return s.store.DeleteByIDs(ids)
}

// Insert preserves per-item transactions and partial success. Source metadata is
// best effort and follows each successful upsert; the batch is not atomic.
func (s *service) Insert(ctx context.Context, in dto.AssetInsert) (dto.AssetInsertResult, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.AssetInsertResult{}, err
	}
	as := s.store
	var results []dto.AssetInsertItem
	var errs []dto.AssetInsertError
	for i, a := range in.Assets {
		var id int64
		var err error
		switch a.Type {
		case "root_domain":
			id, err = as.UpsertRootDomain(db.UpsertRootDomainReq{Domain: a.Domain, ICP: a.ICP, TaskID: in.TaskID})
		case "ip":
			id, err = as.UpsertIP(db.UpsertIPReq{IP: a.IP, BoundDomains: a.BoundDomains, OpenPorts: portServices(a.OpenPorts), TaskID: in.TaskID})
		case "subdomain":
			id, err = as.UpsertSubdomain(db.UpsertSubdomainReq{Domain: a.Domain, RecordType: a.RecordType, RecordValue: a.RecordValue, ICP: a.ICP, TaskID: in.TaskID})
		case "app":
			id, err = as.UpsertApp(db.UpsertAppReq{Name: a.AppName, BundleID: a.BundleID, Category: a.Category, Description: a.Description, ICP: a.AppICP, TaskID: in.TaskID})
		case "service":
			if a.URL != "" {
				svcIP := a.ServiceIP
				if svcIP == "" {
					svcIP = a.IP
				}
				id, err = as.UpsertHTTPService(db.UpsertHTTPServiceReq{URL: a.URL, Technologies: a.Technologies, StatusCode: a.StatusCode, ContentLength: a.ContentLength, PageTitle: a.PageTitle, FaviconMMH3: a.FaviconMMH3, Auth: a.Auth, IP: svcIP, TaskID: in.TaskID})
			} else {
				id, err = as.UpsertOtherService(db.UpsertOtherServiceReq{Domain: a.Domain, IP: a.IP, Port: a.Port, ServiceName: a.ServiceName, Auth: a.Auth, TaskID: in.TaskID})
			}
		case "endpoint":
			svcIP := a.ServiceIP
			if svcIP == "" {
				svcIP = a.IP
			}
			id, err = as.UpsertEndpoint(db.UpsertEndpointReq{URL: a.URL, Method: a.Method, Params: a.Params, IP: svcIP, TaskID: in.TaskID})
		default:
			errs = append(errs, dto.AssetInsertError{Index: i, Error: "unknown type: " + a.Type})
			continue
		}
		if err != nil {
			errs = append(errs, dto.AssetInsertError{Index: i, Error: err.Error()})
			continue
		}
		if in.TaskID > 0 {
			_ = as.SetTaskAssetSource(in.TaskID, id, "api", "通过资产 API 登记", nil)
		}
		results = append(results, dto.AssetInsertItem{Index: i, ID: id, Type: a.Type})
	}
	return dto.AssetInsertResult{Results: results, Errors: errs}, nil
}

func portServices(items []dto.AssetPortService) []db.PortService {
	if items == nil {
		return nil
	}
	out := make([]db.PortService, len(items))
	for i, item := range items {
		out[i] = db.PortService(item)
	}
	return out
}
