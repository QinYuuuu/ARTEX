// Package assetscope normalizes company and task scope rules before persistence.
package assetscope

import (
	"fmt"
	"net"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

func normalizeKeyword(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(value), " "))
}

func looksLikeIPAddress(value string) bool {
	value = strings.TrimSpace(value)
	if strings.Contains(value, "://") || strings.IndexFunc(value, unicode.IsSpace) >= 0 {
		return false
	}
	if strings.Count(value, ":") >= 2 {
		// Require an IPv6-looking prefix. This still catches malformed values such
		// as 2001:db8::zz without treating ordinary colon-delimited keywords as IPs.
		parts := strings.Split(value, ":")
		validSegments := 0
		for _, part := range parts {
			if part == "" {
				if validSegments > 0 || strings.HasPrefix(value, "::") {
					return true
				}
				continue
			}
			if len(part) > 4 {
				return false
			}
			for _, r := range part {
				if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
					return false
				}
			}
			validSegments++
			if validSegments >= 2 {
				return true
			}
		}
		return false
	}
	if !strings.Contains(value, ".") {
		return false
	}
	for _, r := range value {
		if r != '.' && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

// parseScopeInput validates an explicitly typed rule. Legacy callers can omit
// Kind and use the same automatic classification as the single-textarea UI.
func parseScopeInput(input dto.CompanyScopeInput) (dto.ParsedScope, error) {
	kind := strings.ToLower(strings.TrimSpace(input.Kind))
	raw := strings.TrimSpace(input.Value)
	if kind == "" {
		return parseAutoScopeLine(raw)
	}
	switch kind {
	case "domain", "ip", "cidr":
		rule, err := parseScopeLine(raw)
		if err != nil {
			return rule, err
		}
		if rule.Kind != kind {
			return dto.ParsedScope{Kind: kind, Raw: raw}, fmt.Errorf("%q 不是有效的 %s 范围", raw, kind)
		}
		return rule, nil
	case "icp":
		value := db.NormalizeICP(raw)
		if value == "" {
			return dto.ParsedScope{Kind: kind, Raw: raw}, fmt.Errorf("ICP 不能为空")
		}
		return dto.ParsedScope{Kind: kind, Value: value, Raw: raw}, nil
	case "keyword":
		value := normalizeKeyword(raw)
		if value == "" {
			return dto.ParsedScope{Kind: kind, Raw: raw}, fmt.Errorf("企业关键词不能为空")
		}
		return dto.ParsedScope{Kind: kind, Value: value, Raw: raw}, nil
	default:
		return dto.ParsedScope{Kind: kind, Raw: raw}, fmt.Errorf("不支持的范围类型: %s", kind)
	}
}

// parseAutoScopeLine classifies one untyped textarea line. Network-looking and
// domain-looking values remain strict so malformed ranges do not silently become
// Agent keywords; all other non-empty text is a keyword.
func parseAutoScopeLine(line string) (dto.ParsedScope, error) {
	raw := strings.TrimSpace(line)
	if raw == "" {
		return dto.ParsedScope{}, fmt.Errorf("空行")
	}

	if _, _, err := net.ParseCIDR(raw); err == nil {
		return parseScopeLine(raw)
	}
	if ip := net.ParseIP(raw); ip != nil {
		return parseScopeLine(raw)
	}
	if slash := strings.LastIndexByte(raw, '/'); slash > 0 {
		address := strings.TrimSpace(raw[:slash])
		if net.ParseIP(address) != nil || looksLikeIPAddress(address) {
			return dto.ParsedScope{Raw: raw}, fmt.Errorf("无效 CIDR: %s", raw)
		}
	}

	if looksLikeIPAddress(raw) {
		return dto.ParsedScope{Raw: raw}, fmt.Errorf("无效 IP: %s", raw)
	}

	looksLikeDomain := strings.Contains(raw, "://") ||
		(strings.Contains(raw, ".") && strings.IndexFunc(raw, unicode.IsSpace) < 0)
	if looksLikeDomain {
		return parseScopeLine(raw)
	}
	// 备案号本身不含点号（如 京ICP备12345678号-1）。带点的文本多半掺了域名或版本号，
	// 按 ICP 存下来只会得到一条永远匹配不上任何资产的死规则 —— ICP 归属走的是精确
	// 相等比较，所以这类文本归为关键词。
	lower := strings.ToLower(raw)
	if !strings.ContainsAny(raw, ".．。") &&
		(strings.Contains(lower, "icp") || strings.Contains(raw, "备案")) {
		return parseScopeInput(dto.CompanyScopeInput{Kind: "icp", Value: raw})
	}
	return parseScopeInput(dto.CompanyScopeInput{Kind: "keyword", Value: raw})
}

func scopeHostname(raw string) (string, error) {
	candidate := strings.TrimSpace(raw)
	if candidate == "" {
		return "", fmt.Errorf("主机名为空")
	}
	if strings.HasPrefix(candidate, "//") {
		candidate = "http:" + candidate
	} else if !strings.Contains(candidate, "://") {
		candidate = "http://" + candidate
	}
	parsed, err := url.Parse(candidate)
	if err != nil || parsed.Host == "" {
		if err == nil {
			err = fmt.Errorf("缺少主机名")
		}
		return "", err
	}
	host := strings.TrimSuffix(strings.TrimSpace(parsed.Hostname()), ".")
	if host == "" {
		return "", fmt.Errorf("主机名为空")
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.String(), nil
	}
	host, err = idna.Lookup.ToASCII(host)
	if err != nil {
		return "", err
	}
	host = strings.ToLower(host)
	if len(host) > 253 {
		return "", fmt.Errorf("域名超过 253 个字符")
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return "", fmt.Errorf("域名至少需要两个标签")
	}
	for _, label := range labels {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", fmt.Errorf("域名标签无效")
		}
		for _, r := range label {
			if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-') {
				return "", fmt.Errorf("域名包含无效字符")
			}
		}
	}
	return host, nil
}

// parseScopeLine classifies and validates one scope line (root domain / IP /
// CIDR). Guardrails reject bare TLDs and over-broad networks so a rule can never
// swallow the internet. IP ranges must be expressed as CIDR.
func parseScopeLine(line string) (dto.ParsedScope, error) {
	raw := strings.TrimSpace(line)
	r := dto.ParsedScope{Raw: raw}
	if raw == "" {
		return r, fmt.Errorf("空行")
	}
	// CIDR first because URL parsing treats its slash as a path separator.
	if _, ipnet, err := net.ParseCIDR(raw); err == nil {
		ones, bits := ipnet.Mask.Size()
		if bits == 32 && ones < 16 {
			return r, fmt.Errorf("网段过宽(IPv4 需 >= /16): %s", raw)
		}
		if bits == 128 && ones < 32 {
			return r, fmt.Errorf("网段过宽(IPv6 需 >= /32): %s", raw)
		}
		r.Kind, r.Net = "cidr", ipnet.String()
		return r, nil
	}
	// Single IP.
	if ip := net.ParseIP(raw); ip != nil {
		r.Kind = "ip"
		if ip.To4() != nil {
			r.Net = ip.String() + "/32"
		} else {
			r.Net = ip.String() + "/128"
		}
		return r, nil
	}
	host, err := scopeHostname(raw)
	if err != nil {
		return r, fmt.Errorf("无法识别为有效域名/IP/CIDR: %s", raw)
	}
	if ip := net.ParseIP(host); ip != nil {
		r.Kind = "ip"
		if ip.To4() != nil {
			r.Net = ip.String() + "/32"
		} else {
			r.Net = ip.String() + "/128"
		}
		return r, nil
	}
	if looksLikeIPAddress(host) {
		return r, fmt.Errorf("无效 IP: %s", raw)
	}
	if strings.Contains(raw, "-") && strings.Count(raw, ".") >= 6 {
		return r, fmt.Errorf("IP 段请用 CIDR 表示(如 1.2.3.0/24): %s", raw)
	}
	// Domain (registrable). Reject bare TLDs / public suffixes.
	d := db.DomainKey(host)
	if suf, icann := publicsuffix.PublicSuffix(d); icann && suf == d {
		return r, fmt.Errorf("不能用裸 TLD 作为范围: %s", raw)
	}
	r.Kind, r.Domain = "domain", d
	return r, nil
}

// The request body bounds the number of rules. Each original and normalized
// text field has a separate Unicode character limit.
const MaxRuleRunes = 1024

func checkInputLengths(inputs []dto.CompanyScopeInput) error {
	for i, input := range inputs {
		if utf8.RuneCountInString(input.Value) > MaxRuleRunes {
			return fmt.Errorf("企业范围第 %d 条原始值过长: 最多 %d 个字符", i+1, MaxRuleRunes)
		}
	}
	return nil
}

func checkNormalizedLength(i int, rule dto.ParsedScope) error {
	if utf8.RuneCountInString(rule.Value) > MaxRuleRunes {
		return fmt.Errorf("企业范围第 %d 条规范化值过长: 最多 %d 个字符", i+1, MaxRuleRunes)
	}
	return nil
}

// Company permits partial success on create and append. An invalid replacement
// must never reach the store, even when none of the rules were valid.
func Company(inputs []dto.CompanyScopeInput, reset bool) ([]dto.ParsedScope, []string, error) {
	if err := checkInputLengths(inputs); err != nil {
		return nil, nil, err
	}
	var rules []dto.ParsedScope
	var invalid []string
	for _, input := range inputs {
		rule, err := parseScopeInput(input)
		if err != nil {
			invalid = append(invalid, fmt.Sprintf("%s: %v", input.Value, err))
			continue
		}
		rules = append(rules, rule)
	}
	if reset && len(invalid) > 0 {
		return nil, invalid, fmt.Errorf("企业范围包含 %d 条无效规则，未覆盖原有范围", len(invalid))
	}
	for i, rule := range rules {
		if err := checkNormalizedLength(i, rule); err != nil {
			return nil, invalid, err
		}
	}
	return rules, invalid, nil
}

// CompanyLines accepts the legacy untyped format used by agents and sync.
func CompanyLines(lines []string) ([]dto.ParsedScope, []string, error) {
	inputs := make([]dto.CompanyScopeInput, len(lines))
	for i, line := range lines {
		inputs[i].Value = line
	}
	return Company(inputs, false)
}

// TaskAssets rejects the entire registration on the first invalid item.
func TaskAssets(taskID int64, inputs []dto.CompanyScopeInput) ([]dto.TaskScope, error) {
	if taskID <= 0 {
		return nil, fmt.Errorf("task id must be positive")
	}
	if len(inputs) == 0 {
		return nil, fmt.Errorf("scope is required")
	}
	if err := checkInputLengths(inputs); err != nil {
		return nil, err
	}
	scopes := make([]dto.TaskScope, len(inputs))
	for i, input := range inputs {
		rule, err := parseScopeInput(input)
		if err != nil {
			return nil, fmt.Errorf("第 %d 条范围无效: %v", i+1, err)
		}
		if err := checkNormalizedLength(i, rule); err != nil {
			return nil, err
		}
		kind := rule.Kind
		if kind == "domain" {
			kind = "root_domain"
		}
		scopes[i] = dto.TaskScope{
			TaskID: taskID, Kind: kind, Domain: rule.Domain, Net: rule.Net, Value: rule.Value,
			Source: "manual", Reason: "用户在测试资产页手工新增",
		}
	}
	return scopes, nil
}
