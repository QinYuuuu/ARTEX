package assetsync

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Autumn-27/artex/builder/mcpclient"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component/assetscope"
)

// Run preserves per-item writes and partial success; this is not a batch transaction.
func (s *service) Run(ctx context.Context, req dto.AssetSyncInput) (dto.AssetSyncResult, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.AssetSyncResult{}, err
	}
	as, cs := s.assets, s.companies
	if as == nil || cs == nil {
		return dto.AssetSyncResult{}, apperrors.New(apperrors.Unavailable, "database unavailable")
	}
	if req.Dimension != "project" && req.Dimension != "task" {
		return dto.AssetSyncResult{}, apperrors.New(apperrors.Invalid, "dimension 必须是 project 或 task")
	}
	if len(req.Targets) == 0 {
		return dto.AssetSyncResult{}, apperrors.New(apperrors.Invalid, "targets 不能为空")
	}
	if len(req.AssetTypes) == 0 {
		req.AssetTypes = []string{"subdomain", "service", "app"}
	}
	pageSize := req.PageSize
	if pageSize <= 0 || pageSize > 500 {
		pageSize = syncDefaultPage
	}

	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cl, err := s.connect(ctx)
	if err != nil {
		return dto.AssetSyncResult{}, upstream(err)
	}
	defer cl.Close()

	synced := map[string]int{"subdomain": 0, "app": 0, "service": 0, "ip": 0}
	var companies []string
	var warnings, errs []string
	madeCompany := false

	for _, target := range req.Targets {
		filter := map[string]any{}
		switch req.Dimension {
		case "project":
			filter["project"] = []string{target}
			if req.CreateCompany {
				name, roots, perr := projectMeta(ctx, cl, target)
				if perr != nil {
					warnings = append(warnings, fmt.Sprintf("项目 %s 详情获取失败: %v", target, perr))
				} else if name != "" {
					cid, cerr := cs.UpsertByName(name)
					if cerr != nil {
						warnings = append(warnings, fmt.Sprintf("公司 %s 创建失败: %v", name, cerr))
					} else {
						companies = append(companies, name)
						madeCompany = true
						if len(roots) > 0 {
							if rules, _, err := assetscope.CompanyLines(roots); err == nil {
								_, _, _ = cs.AddScope(cid, rules, "scopesentry:"+name)
							}
						}
					}
				}
			}
		case "task":
			filter["task"] = []string{target}
		}

		for _, at := range req.AssetTypes {
			ssType, ok := map[string]string{"subdomain": "subdomain", "service": "asset", "app": "app"}[at]
			if !ok {
				warnings = append(warnings, "未知资产类型，已跳过: "+at)
				continue
			}
			items, truncated, ferr := pageAll(ctx, cl, ssType, filter, pageSize)
			if ferr != nil {
				errs = append(errs, fmt.Sprintf("%s(%s) 拉取失败: %v", at, target, ferr))
				continue
			}
			if truncated {
				warnings = append(warnings, fmt.Sprintf("%s(%s) 达到 %d 条上限，已截断", at, target, syncMaxPerType))
			}
			for _, raw := range items {
				if e := ingest(as, at, raw, synced); e != "" {
					errs = append(errs, e)
				}
			}
		}
	}

	// Rebuild company attribution so freshly-synced assets attach to their company
	// (scope was written above; assets came after).
	if madeCompany {
		_ = cs.RecomputeAttribution()
	}

	return dto.AssetSyncResult{Synced: synced, Companies: companies, Warnings: warnings, Errors: errs}, nil
}

func projectMeta(ctx context.Context, client mcpclient.ScopeSentryClient, id string) (name string, roots []string, err error) {
	project, err := client.Project(ctx, id)
	if err != nil {
		return "", nil, err
	}
	for _, line := range strings.Split(project.Target, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			roots = append(roots, trimmed)
		}
	}
	return project.Name, roots, nil
}

// pageAll discards no fetched values itself. Run keeps the legacy behavior of
// skipping an entire type if any page fails, even when earlier pages succeeded.
func pageAll(ctx context.Context, client mcpclient.ScopeSentryClient, typ string, filter map[string]any, pageSize int) (items []json.RawMessage, truncated bool, err error) {
	for page := 1; ; page++ {
		list, err := client.Assets(ctx, dto.ScopeSentryAssetQuery{Type: typ, Filter: filter, Page: page, Size: pageSize})
		if err != nil {
			return items, truncated, err
		}
		if len(list) == 0 {
			break
		}
		items = append(items, list...)
		if len(items) >= syncMaxPerType {
			items = items[:syncMaxPerType]
			truncated = true
			break
		}
		if len(list) < pageSize {
			break
		}
	}
	return items, truncated, nil
}
