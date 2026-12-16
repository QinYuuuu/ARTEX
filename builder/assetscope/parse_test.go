package assetscope

import (
	"strings"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

// TestParseScopeLine covers classification + guardrails without a DB.
func TestParseScopeLine(t *testing.T) {
	cases := []struct {
		in      string
		kind    string
		wantErr bool
	}{
		{"example.com", "domain", false},
		{"https://sub.example.com/path", "domain", false},
		{"1.2.3.4", "ip", false},
		{"10.0.0.0/8", "", true}, // over-broad IPv4 (< /16)
		{"198.51.100.0/24", "cidr", false},
		{"co.uk", "", true}, // bare public suffix
		{"not a host", "", true},
		{"1.2.3.1-1.2.3.9", "", true}, // ranges must be CIDR
	}
	for _, c := range cases {
		r, err := parseScopeLine(c.in)
		if c.wantErr {
			if err == nil {
				t.Errorf("parseScopeLine(%q) want error, got %+v", c.in, r)
			}
			continue
		}
		if err != nil {
			t.Errorf("parseScopeLine(%q) unexpected error: %v", c.in, err)
			continue
		}
		if r.Kind != c.kind {
			t.Errorf("parseScopeLine(%q) kind=%q want %q", c.in, r.Kind, c.kind)
		}
	}
}

func TestParseAutoScopeLine(t *testing.T) {
	cases := []struct {
		name       string
		input      string
		kind       string
		normalized string
		wantErr    bool
	}{
		{name: "domain", input: "example.com", kind: "domain", normalized: "example.com"},
		{name: "url", input: "https://sub.example.com/path", kind: "domain", normalized: "sub.example.com"},
		{name: "url query", input: "https://example.com/path?source=x", kind: "domain", normalized: "example.com"},
		{name: "url credentials", input: "https://user:pass@example.com/path", kind: "domain", normalized: "example.com"},
		{name: "url ip", input: "http://203.0.113.10/path", kind: "ip", normalized: "203.0.113.10/32"},
		{name: "ipv4", input: "203.0.113.10", kind: "ip", normalized: "203.0.113.10/32"},
		{name: "ipv6", input: "2001:db8::10", kind: "ip", normalized: "2001:db8::10/128"},
		{name: "cidr", input: "198.51.100.0/24", kind: "cidr", normalized: "198.51.100.0/24"},
		{name: "icp latin", input: "京 ICP备 123号", kind: "icp", normalized: "京icp备123号"},
		{name: "icp chinese", input: "沪网备案 9988", kind: "icp", normalized: "沪网备案9988"},
		{name: "icp domain", input: "icp.example.com", kind: "domain", normalized: "icp.example.com"},
		{name: "icp url query", input: "https://example.com/path?icp=1", kind: "domain", normalized: "example.com"},
		// 备案号不含点号：掺了域名/版本号的描述性文字归关键词，否则会存成一条
		// 永远匹配不上的死 ICP 规则。
		{name: "icp with domain text", input: "备案 www.example.com", kind: "keyword", normalized: "备案 www.example.com"},
		{name: "icp with version text", input: "某公司 ICP v1.0", kind: "keyword", normalized: "某公司 icp v1.0"},
		{name: "icp fullwidth dot", input: "备案 例．com", kind: "keyword", normalized: "备案 例．com"},
		{name: "keyword", input: "  ACME   Security  ", kind: "keyword", normalized: "acme security"},
		{name: "colon keyword", input: "ACME: Cloud: Security", kind: "keyword", normalized: "acme: cloud: security"},
		{name: "empty", input: "  ", wantErr: true},
		{name: "invalid cidr", input: "10.0.0.0/not-a-prefix", wantErr: true},
		{name: "invalid ipv4", input: "999.0.0.1", wantErr: true},
		{name: "invalid ipv6", input: "2001:db8::zz", wantErr: true},
		{name: "invalid ipv6 cidr", input: "2001:db8::zz/64", wantErr: true},
		{name: "overbroad cidr", input: "10.0.0.0/8", wantErr: true},
		{name: "bare suffix", input: "co.uk", wantErr: true},
		{name: "empty domain label", input: "foo..example.com", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rule, err := parseAutoScopeLine(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseAutoScopeLine(%q) = %+v, want error", tc.input, rule)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseAutoScopeLine(%q): %v", tc.input, err)
			}
			if rule.Kind != tc.kind {
				t.Fatalf("kind=%q want %q", rule.Kind, tc.kind)
			}
			got := rule.Value
			if rule.Kind == "domain" {
				got = rule.Domain
			} else if rule.Kind == "ip" || rule.Kind == "cidr" {
				got = rule.Net
			}
			if got != tc.normalized {
				t.Fatalf("normalized=%q want %q", got, tc.normalized)
			}
		})
	}
}

func TestParseStructuredCompanyScope(t *testing.T) {
	icp, err := parseScopeInput(dto.CompanyScopeInput{Kind: "ICP", Value: " 京ICP 备 123号-1\t"})
	if err != nil {
		t.Fatalf("parse ICP: %v", err)
	}
	if icp.Kind != "icp" || icp.Value != "京icp备123号-1" {
		t.Fatalf("unexpected normalized ICP: %+v", icp)
	}
	keyword, err := parseScopeInput(dto.CompanyScopeInput{Kind: "keyword", Value: "  ACME   Security  "})
	if err != nil {
		t.Fatalf("parse keyword: %v", err)
	}
	if keyword.Value != "acme security" {
		t.Fatalf("unexpected normalized keyword: %+v", keyword)
	}
	if _, err := parseScopeInput(dto.CompanyScopeInput{Kind: "ip", Value: "example.com"}); err == nil {
		t.Fatal("typed IP accepted a domain")
	}
}

func TestScopeLimitsAndValidationModes(t *testing.T) {
	boundary := strings.Repeat("界", MaxRuleRunes)
	rules, invalid, err := CompanyLines([]string{boundary})
	require.NoError(t, err)
	require.Empty(t, invalid)
	require.Len(t, rules, 1)
	_, _, err = CompanyLines([]string{"example.com", boundary + "界"})
	require.EqualError(t, err, "企业范围第 2 条原始值过长: 最多 1024 个字符")

	bulk := make([]dto.CompanyScopeInput, 1000)
	for i := range bulk {
		bulk[i].Value = "example.com"
	}
	rules, invalid, err = Company(bulk, false)
	require.NoError(t, err)
	require.Empty(t, invalid)
	require.Len(t, rules, len(bulk))

	inputs := []dto.CompanyScopeInput{{Kind: "domain", Value: "com"}, {Kind: "cidr", Value: "1.2.3.4/8"}}
	rules, invalid, err = Company(inputs, false)
	require.NoError(t, err)
	require.Empty(t, rules)
	require.Len(t, invalid, 2)
	_, _, err = Company(inputs, true)
	require.EqualError(t, err, "企业范围包含 2 条无效规则，未覆盖原有范围")
	_, err = TaskAssets(7, inputs)
	require.ErrorContains(t, err, "第 1 条范围无效")
}

func TestTaskAssetsMapsNormalizedRulesAndManualProvenance(t *testing.T) {
	scopes, err := TaskAssets(7, []dto.CompanyScopeInput{
		{Value: "https://API.Example.com/path"}, {Kind: "ip", Value: "192.0.2.1"},
		{Value: "192.0.2.9/24"}, {Kind: "keyword", Value: " ACME  Co "},
	})
	require.NoError(t, err)
	const reason = "用户在测试资产页手工新增"
	require.Equal(t, []dto.TaskScope{
		{TaskID: 7, Source: "manual", Reason: reason, Kind: "root_domain", Domain: "api.example.com"},
		{TaskID: 7, Source: "manual", Reason: reason, Kind: "ip", Net: "192.0.2.1/32"},
		{TaskID: 7, Source: "manual", Reason: reason, Kind: "cidr", Net: "192.0.2.0/24"},
		{TaskID: 7, Source: "manual", Reason: reason, Kind: "keyword", Value: "acme co"},
	}, scopes)
}
