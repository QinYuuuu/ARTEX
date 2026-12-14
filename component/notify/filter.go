package notify

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
)

// severityRank 把漏洞级别映射成可比较的序数。未知级别返回 0，因此任何
// min_severity 设置都会把未知级别挡在外面——存疑时不推，避免误报刷屏。
var severityRank = map[string]int{
	"low":      1,
	"medium":   2,
	"high":     3,
	"critical": 4,
}

// 读取旧配置时保留能解析的字段，错误不能中断通知分派。
func parseFilter(raw []byte) dto.NotifyFilter {
	var f dto.NotifyFilter
	_ = json.Unmarshal(raw, &f)
	return f
}

// 写入时拒绝未知门槛，以免拼写错误导致所有级别都通过。
func validateFilter(f dto.NotifyFilter) error {
	if _, ok := severityRank[f.MinSeverity]; f.MinSeverity != "" && !ok {
		return fmt.Errorf("最低级别 %q 无效，可选：low / medium / high / critical，或留空表示不限", f.MinSeverity)
	}
	return nil
}

func matchFilter(f dto.NotifyFilter, s dto.NotifySnapshot) bool {
	// 状态变更事件只有显式开启的渠道才接收。默认关，因为绝大多数使用者
	// 期望「推送」指的是「发现新漏洞」，而不是流水账式地跟进每个状态流转。
	if s.Kind == dto.NotifyEventFindingStatusChanged && !f.OnStatusChange {
		return false
	}
	if severityRank[s.Severity] < severityRank[f.MinSeverity] {
		return false
	}
	if len(f.TaskIDs) > 0 && !slices.Contains(f.TaskIDs, s.TaskID) {
		return false
	}
	if len(f.AssetIDs) > 0 && !intersectsInt(f.AssetIDs, s.AssetIDs) {
		return false
	}
	// 排除优先：命中任一排除关键词即出局，即便同时命中了包含列表。
	if len(f.VulnClassExclude) > 0 && containsAnyFold(s.VulnClass, f.VulnClassExclude) {
		return false
	}
	if len(f.VulnClassInclude) > 0 && !containsAnyFold(s.VulnClass, f.VulnClassInclude) {
		return false
	}
	return true
}

func intersectsInt(a, b []int64) bool {
	// 小集合线性扫描即可；两边的量级都是「人手勾选的几十个」，
	// 建 map 的开销大于收益。
	for _, v := range b {
		if slices.Contains(a, v) {
			return true
		}
	}
	return false
}

// containsAnyFold 报告 s 是否包含 keywords 中任一关键词（大小写不敏感）。
func containsAnyFold(s string, keywords []string) bool {
	lower := strings.ToLower(s)
	for _, kw := range keywords {
		kw = strings.ToLower(strings.TrimSpace(kw))
		if kw != "" && strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}
