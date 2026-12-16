// Package assetgate evaluates stored asset rules for agent tool calls.
package assetgate

import (
	"context"
	"fmt"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
)

// Gate provides the two read-only checks used by agent tools.
type Gate interface {
	// CheckAssetsIntercept returns rejection descriptions in asset query order.
	CheckAssetsIntercept(ctx context.Context, taskID int64, ids []int64) ([]string, error)
	// CheckAssetInputs returns rejection messages keyed by the original batch index.
	CheckAssetInputs(ctx context.Context, taskID int64, inputs []dto.AssetInterceptTarget) map[int]string
}

type service struct {
	global db.AssetInterceptStore
	assets db.AssetStore
}

func New() Gate {
	pg := db.GetDB()
	return &service{global: db.NewAssetInterceptStoreWithDB(pg), assets: db.NewAssetStoreWithDB(pg)}
}

type ruleSet struct {
	block, allow []dto.AssetInterceptRule
}

// Global rules always block and take precedence over task rules.
// Return them even on a task read error so insertion can still enforce them.
func (s *service) withTaskRules(global []db.AssetInterceptRule, taskID int64) (ruleSet, error) {
	var rules ruleSet
	for _, row := range global {
		rules.block = append(rules.block, dto.AssetInterceptRule(row))
	}
	if taskID <= 0 {
		return rules, nil
	}
	task, err := s.assets.ListTaskInterceptRules(taskID)
	if err != nil {
		return rules, err
	}
	for _, row := range task {
		r := dto.AssetInterceptRule(row)
		if r.Action == "allow" {
			rules.allow = append(rules.allow, r)
		} else {
			rules.block = append(rules.block, r)
		}
	}
	return rules, nil
}

func (r ruleSet) evaluate(target dto.AssetInterceptTarget) decision {
	domains, ips, urls := interceptCandidates(target)
	return evaluateAssetGate(r.block, r.allow, domains, ips, urls)
}

func (s *service) CheckAssetsIntercept(ctx context.Context, taskID int64, ids []int64) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if s.global == nil || s.assets == nil {
		return nil, apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	global, err := s.global.List(ctx)
	if err != nil {
		return nil, err
	}
	rules, err := s.withTaskRules(global, taskID)
	if err != nil {
		return nil, err
	}
	if len(rules.block) == 0 && !hasEnabledRule(rules.allow) {
		return nil, nil
	}
	// Scope must not hide an asset referenced by an intent.
	assets, err := s.assets.GetByIDs(ids)
	if err != nil {
		return nil, err
	}
	var hits []string
	for _, a := range assets {
		d := rules.evaluate(dto.AssetInterceptTarget{
			Domain: a.Domain, RootDomain: a.RootDomain, BoundDomains: a.BoundDomains,
			IP: a.IP, URL: a.URL,
		})
		if !d.Allowed {
			hits = append(hits, fmt.Sprintf("%s → %s", assetLabel(a), d.Reason))
		}
	}
	return hits, nil
}

func (s *service) CheckAssetInputs(ctx context.Context, taskID int64, inputs []dto.AssetInterceptTarget) map[int]string {
	// Insertion checks each batch against whichever rule sources were available.
	if s.global == nil || s.assets == nil {
		return nil
	}
	// Keep any rows returned alongside a read error, as in the original insert path.
	global, _ := s.global.List(ctx)
	rules, _ := s.withTaskRules(global, taskID)
	rejected := make(map[int]string)
	for i, item := range inputs {
		if d := rules.evaluate(item); !d.Allowed {
			rejected[i] = fmt.Sprintf("资产 %s %s，已禁止插入", assetInputLabel(item), d.Reason)
		}
	}
	return rejected
}

// assetLabel 返回资产的简短标识，用于给 agent 的说明消息。
func assetLabel(a *db.Asset) string {
	var target string
	switch {
	case a.Domain != "":
		target = a.Domain
	case a.URL != "":
		target = a.URL
	case a.IP != "":
		target = a.IP
	default:
		target = fmt.Sprintf("#%d", a.ID)
	}
	return fmt.Sprintf("资产#%d[%s] %s", a.ID, a.Type, target)
}

// assetInputLabel 返回一条待插入资产的简短标识，用于拦截说明消息。
func assetInputLabel(item dto.AssetInterceptTarget) string {
	typ := strings.TrimSpace(item.Type)
	var target string
	switch {
	case strings.TrimSpace(item.Domain) != "":
		target = strings.TrimSpace(item.Domain)
	case strings.TrimSpace(item.URL) != "":
		target = strings.TrimSpace(item.URL)
	case strings.TrimSpace(item.IP) != "":
		target = strings.TrimSpace(item.IP)
	case strings.TrimSpace(item.ServiceIP) != "":
		target = strings.TrimSpace(item.ServiceIP)
	default:
		target = "(未知)"
	}
	if typ != "" {
		return fmt.Sprintf("[%s] %s", typ, target)
	}
	return target
}
