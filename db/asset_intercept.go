package db

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/uptrace/bun"
)

// AssetInterceptRule is one row of asset_intercept_rules — a global asset
// blocklist entry. Unlike intercept_rules (which matches tool name / input),
// these match the *target asset*: an exact/fuzzy domain·ip·url, or a CIDR range.
// This layer only stores rules; the matching/enforcement logic lives elsewhere.
type AssetInterceptRule struct {
	ID      int64  `json:"id"`
	Enabled bool   `json:"enabled"`
	Kind    string `json:"kind"` // exact_domain|exact_ip|exact_url|fuzzy_domain|fuzzy_ip|fuzzy_url|cidr
	Pattern string `json:"pattern"`
	Note    string `json:"note"`
	Builtin bool   `json:"builtin"`
	// Action 仅用于任务级规则：'block'=拦截 'allow'=允许(白名单)。
	// 全局规则(asset_intercept_rules)不带此列，恒为空，视为拦截。
	Action    string    `json:"action,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

const assetInterceptRuleCols = `id, enabled, kind, pattern, note, builtin, created_at, updated_at`

// AssetInterceptStore owns persistence for the global asset blocklist.
type AssetInterceptStore interface {
	List(context.Context) ([]AssetInterceptRule, error)
	Create(context.Context, AssetInterceptRule) (AssetInterceptRule, error)
	Update(context.Context, int64, AssetInterceptRule) (AssetInterceptRule, error)
	Delete(context.Context, int64) error
	Toggle(context.Context, int64, bool) error
}

type assetInterceptStore struct{ db *DB }

func NewAssetInterceptStore() AssetInterceptStore { return NewAssetInterceptStoreWithDB(GetDB()) }
func NewAssetInterceptStoreWithDB(pg *DB) AssetInterceptStore {
	if pg == nil {
		return nil
	}
	return &assetInterceptStore{db: pg}
}

func (s *assetInterceptStore) List(ctx context.Context) ([]AssetInterceptRule, error) {
	return listAssetInterceptRules(ctx, s.db.Core.NewSelect())
}

func listAssetInterceptRules(ctx context.Context, q *bun.SelectQuery) ([]AssetInterceptRule, error) {
	var rows []AssetInterceptRule
	err := q.Table("asset_intercept_rules").ColumnExpr(assetInterceptRuleCols).
		OrderExpr("builtin DESC, id DESC").Scan(ctx, &rows)
	return rows, err
}

func (s *assetInterceptStore) Create(ctx context.Context, in AssetInterceptRule) (AssetInterceptRule, error) {
	// Only editable fields are accepted; the database supplies IDs and timestamps.
	values := map[string]any{"enabled": in.Enabled, "kind": in.Kind, "pattern": in.Pattern, "note": in.Note, "builtin": false}
	var row AssetInterceptRule
	err := s.db.Core.NewInsert().Model(&values).Table("asset_intercept_rules").Returning(assetInterceptRuleCols).Scan(ctx, &row)
	return row, err
}

func (s *assetInterceptStore) Update(ctx context.Context, id int64, in AssetInterceptRule) (AssetInterceptRule, error) {
	var row AssetInterceptRule
	err := s.db.Core.NewUpdate().Table("asset_intercept_rules").
		Set("enabled = ?", in.Enabled).Set("kind = ?", in.Kind).Set("pattern = ?", in.Pattern).Set("note = ?", in.Note).
		Where("id = ?", id).Returning(assetInterceptRuleCols).Scan(ctx, &row)
	return row, err
}

func (s *assetInterceptStore) Delete(ctx context.Context, id int64) error {
	_, err := s.db.Core.NewDelete().Table("asset_intercept_rules").Where("id = ?", id).Exec(ctx)
	return err
}

func (s *assetInterceptStore) Toggle(ctx context.Context, id int64, enabled bool) error {
	_, err := s.db.Core.NewUpdate().Table("asset_intercept_rules").Set("enabled = ?", enabled).Where("id = ?", id).Exec(ctx)
	return err
}

// Existing rule readers delegate to the same Store without opening another pool.
func (d *DB) ListAssetInterceptRules() ([]AssetInterceptRule, error) {
	return NewAssetInterceptStoreWithDB(d).List(context.Background())
}

// TaskInterceptRuleInput is one task-level rule supplied at task creation.
// Action: 'block'=拦截 'allow'=允许(白名单)；空视为 'block'。
type TaskInterceptRuleInput struct {
	Enabled bool   `json:"enabled"`
	Action  string `json:"action"`
	Kind    string `json:"kind"`
	Pattern string `json:"pattern"`
	Note    string `json:"note"`
}

const taskInterceptRuleCols = `id, enabled, action, kind, pattern, note, created_at, updated_at`

// ListTaskInterceptRules returns a task's rules (both block and allow) as
// AssetInterceptRule (Builtin always false; Action carries block/allow). taskID
// <= 0 returns nothing.
func (s *assetStoreImpl) ListTaskInterceptRules(taskID int64) ([]AssetInterceptRule, error) {
	if taskID <= 0 {
		return nil, nil
	}
	var out []AssetInterceptRule
	err := s.core.NewSelect().Table("task_intercept_rules").ColumnExpr(taskInterceptRuleCols).
		Where("task_id = ?", taskID).Order("action", "id").Scan(context.Background(), &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// TaskInterceptRulesSplit loads a task's rules and splits them into block and
// allow sets, for the enforcement gate.
func (s *assetStoreImpl) TaskInterceptRulesSplit(taskID int64) (block, allow []AssetInterceptRule, err error) {
	rules, err := s.ListTaskInterceptRules(taskID)
	if err != nil {
		return nil, nil, err
	}
	for _, r := range rules {
		if r.Action == "allow" {
			allow = append(allow, r)
		} else {
			block = append(block, r)
		}
	}
	return block, allow, nil
}

func normalizeRuleAction(action string) string {
	if action == "allow" {
		return "allow"
	}
	return "block"
}

func taskInterceptValues(action, kind, pattern, note string, enabled bool) (map[string]any, error) {
	if err := postgresTextError(kind, pattern, note); err != nil {
		return nil, err
	}
	return map[string]any{"enabled": enabled, "action": normalizeRuleAction(action), "kind": kind, "pattern": pattern, "note": note}, nil
}

// CreateTaskInterceptRule inserts a rule under a task.
func (s *assetStoreImpl) CreateTaskInterceptRule(taskID int64, action, kind, pattern, note string, enabled bool) (AssetInterceptRule, error) {
	var rule AssetInterceptRule
	values, err := taskInterceptValues(action, kind, pattern, note, enabled)
	if err != nil {
		return rule, err
	}
	values["task_id"] = taskID
	err = s.core.NewInsert().Table("task_intercept_rules").Model(&values).
		Returning(taskInterceptRuleCols).Scan(context.Background(), &rule)
	return rule, err
}

// UpdateTaskInterceptRule replaces the editable fields of a task's rule (scoped
// by task_id so a rule can only be edited through its owning task).
func (s *assetStoreImpl) UpdateTaskInterceptRule(taskID, ruleID int64, action, kind, pattern, note string, enabled bool) (AssetInterceptRule, error) {
	var rule AssetInterceptRule
	values, err := taskInterceptValues(action, kind, pattern, note, enabled)
	if err != nil {
		return rule, err
	}
	err = s.core.NewUpdate().Table("task_intercept_rules").Model(&values).
		Where("id = ? AND task_id = ?", ruleID, taskID).
		Returning(taskInterceptRuleCols).Scan(context.Background(), &rule)
	return rule, err
}

// DeleteTaskInterceptRule removes a task's rule. Returns false if not found.
func (s *assetStoreImpl) DeleteTaskInterceptRule(taskID, ruleID int64) (bool, error) {
	res, err := s.core.NewDelete().Table("task_intercept_rules").
		Where("id = ? AND task_id = ?", ruleID, taskID).Exec(context.Background())
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ToggleTaskInterceptRule flips the enabled state of a task's rule.
func (s *assetStoreImpl) ToggleTaskInterceptRule(taskID, ruleID int64, enabled bool) error {
	_, err := s.core.NewUpdate().Table("task_intercept_rules").
		Set("enabled = ?", enabled).Where("id = ? AND task_id = ?", ruleID, taskID).Exec(context.Background())
	return err
}

// 将目标资产的域名、IP 或 URL 与启用中的规则匹配。agent 工具 add_intent 和
// insert_assets 在下发意图或插入资产前调用，命中则拒绝。

// AssetInterceptKindLabel 返回 kind 的中文标签，用于给 agent 的说明消息。
func AssetInterceptKindLabel(kind string) string {
	switch kind {
	case "exact_domain":
		return "域名(全等)"
	case "exact_ip":
		return "IP(全等)"
	case "exact_url":
		return "URL(全等)"
	case "fuzzy_domain":
		return "域名(模糊)"
	case "fuzzy_ip":
		return "IP(模糊)"
	case "fuzzy_url":
		return "URL(模糊)"
	case "cidr":
		return "CIDR 网段"
	}
	return kind
}

// Reason 返回一条可读的命中原因，形如：命中资产拦截规则 [域名(模糊): .gov.cn]（备注）。
func (r AssetInterceptRule) Reason() string {
	s := fmt.Sprintf("命中资产拦截规则 [%s: %s]", AssetInterceptKindLabel(r.Kind), r.Pattern)
	if note := strings.TrimSpace(r.Note); note != "" {
		s += "（" + note + "）"
	}
	return s
}

// matchOne 判断单条启用规则是否命中给定的域名/IP/URL 候选串，返回命中的具体值。
func matchOne(r AssetInterceptRule, domains, ips, urls []string) (string, bool) {
	p := strings.TrimSpace(r.Pattern)
	if p == "" {
		return "", false
	}
	switch r.Kind {
	case "exact_domain":
		for _, d := range domains {
			if strings.EqualFold(strings.TrimSpace(d), p) {
				return d, true
			}
		}
	case "exact_ip":
		for _, ip := range ips {
			if strings.TrimSpace(ip) == p {
				return ip, true
			}
		}
	case "exact_url":
		for _, u := range urls {
			if strings.TrimSpace(u) == p {
				return u, true
			}
		}
	case "fuzzy_domain":
		lp := strings.ToLower(p)
		for _, d := range domains {
			if d != "" && strings.Contains(strings.ToLower(d), lp) {
				return d, true
			}
		}
	case "fuzzy_ip":
		for _, ip := range ips {
			if ip != "" && strings.Contains(ip, p) {
				return ip, true
			}
		}
	case "fuzzy_url":
		lp := strings.ToLower(p)
		for _, u := range urls {
			if u != "" && strings.Contains(strings.ToLower(u), lp) {
				return u, true
			}
		}
	case "cidr":
		_, ipnet, err := net.ParseCIDR(p)
		if err != nil {
			return "", false
		}
		for _, ip := range ips {
			if pip := net.ParseIP(strings.TrimSpace(ip)); pip != nil && ipnet.Contains(pip) {
				return ip, true
			}
		}
	}
	return "", false
}

// MatchAssetInterceptRules 返回第一条命中给定 域名/IP/URL 候选串的启用规则，及命中的具体值。
// 供 insert_assets 用原始输入（尚未落库的 assetInputItem）匹配。
func MatchAssetInterceptRules(rules []AssetInterceptRule, domains, ips, urls []string) (AssetInterceptRule, string, bool) {
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		if v, ok := matchOne(r, domains, ips, urls); ok {
			return r, v, true
		}
	}
	return AssetInterceptRule{}, "", false
}

// interceptCandidates 提取一个已落库资产用于拦截匹配的 域名/IP/URL 候选串。
// URL 的 host 会被拆出并归类，使「只带 URL」的服务类资产也能被 域名/IP 规则命中。
func (a *Asset) interceptCandidates() (domains, ips, urls []string) {
	add := func(dst *[]string, s string) {
		if s = strings.TrimSpace(s); s != "" {
			*dst = append(*dst, s)
		}
	}
	add(&domains, a.Domain)
	add(&domains, a.RootDomain)
	for _, d := range a.BoundDomains {
		add(&domains, d)
	}
	add(&ips, a.IP)
	add(&urls, a.URL)
	if a.URL != "" {
		if u, err := url.Parse(a.URL); err == nil {
			if h := u.Hostname(); h != "" {
				if net.ParseIP(h) != nil {
					add(&ips, h)
				} else {
					add(&domains, h)
				}
			}
		}
	}
	return domains, ips, urls
}

// InterceptLabel 返回资产的简短标识，用于给 agent 的说明消息。
func (a *Asset) InterceptLabel() string {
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

// hasEnabledRule 判断规则集里是否存在任一启用规则。
func hasEnabledRule(rules []AssetInterceptRule) bool {
	for _, r := range rules {
		if r.Enabled {
			return true
		}
	}
	return false
}

// AssetGateDecision 是「先拦截后允许」闸门对一组候选串的判定结果。
type AssetGateDecision struct {
	Allowed bool
	Reason  string // 被拒原因（不含资产标识）；Allowed=true 时为空
}

// EvaluateAssetGate 执行任务级闸门判定：
//  1. 命中任一启用的 blockRules → 拒绝（拦截原因）。
//  2. 否则若 allowRules 存在启用项且都不命中 → 拒绝（不在允许范围）。
//  3. 否则放行。
//
// allowRules 为空/无启用项时，允许闸门不生效（即不启用白名单，全部放行），
// 避免「未配置允许规则」把所有资产挡掉。
func EvaluateAssetGate(blockRules, allowRules []AssetInterceptRule, domains, ips, urls []string) AssetGateDecision {
	if rule, _, ok := MatchAssetInterceptRules(blockRules, domains, ips, urls); ok {
		return AssetGateDecision{Allowed: false, Reason: rule.Reason()}
	}
	if hasEnabledRule(allowRules) {
		if _, _, ok := MatchAssetInterceptRules(allowRules, domains, ips, urls); !ok {
			return AssetGateDecision{Allowed: false, Reason: "不在任务允许(白名单)范围内，不允许测试"}
		}
	}
	return AssetGateDecision{Allowed: true}
}

// AssetInterceptHit 描述一个被闸门拒绝的资产（拦截命中 或 不在允许范围）。
type AssetInterceptHit struct {
	Asset  *Asset
	Reason string // 可读原因
}

// Describe 返回一条可读的说明：资产信息 + 原因。
func (h AssetInterceptHit) Describe() string {
	return fmt.Sprintf("%s → %s", h.Asset.InterceptLabel(), h.Reason)
}

func (s *assetStoreImpl) ListAssetInterceptRules() ([]AssetInterceptRule, error) {
	return listAssetInterceptRules(context.Background(), s.core.NewSelect())
}

// CheckAssetsIntercept 按 id 载入资产，逐个执行「先拦截后允许」闸门判定，返回所有
// 被拒的资产。拦截规则 = 全局 ∪ 任务级 block；允许规则 = 任务级 allow（仅本任务）。
// 无 id 时快速返回。用全局 GetByIDs（不受任务范围过滤）以保证拦截不被 scope 削弱。
func (s *assetStoreImpl) CheckAssetsIntercept(taskID int64, ids []int64) ([]AssetInterceptHit, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	blockRules, err := s.ListAssetInterceptRules()
	if err != nil {
		return nil, err
	}
	var allowRules []AssetInterceptRule
	if taskID > 0 {
		tb, ta, err := s.TaskInterceptRulesSplit(taskID)
		if err != nil {
			return nil, err
		}
		blockRules = append(blockRules, tb...)
		allowRules = ta
	}
	// 既无拦截规则、也无启用的允许规则 → 无需判定，全部放行。
	if len(blockRules) == 0 && !hasEnabledRule(allowRules) {
		return nil, nil
	}
	assets, err := s.GetByIDs(ids)
	if err != nil {
		return nil, err
	}
	var hits []AssetInterceptHit
	for _, a := range assets {
		domains, ips, urls := a.interceptCandidates()
		if d := EvaluateAssetGate(blockRules, allowRules, domains, ips, urls); !d.Allowed {
			hits = append(hits, AssetInterceptHit{Asset: a, Reason: d.Reason})
		}
	}
	return hits, nil
}
