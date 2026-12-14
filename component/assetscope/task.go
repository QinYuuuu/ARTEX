package assetscope

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
)

// stripHostPort drops a trailing :port from a host:port / ip:port / [ipv6]:port
// value, returning the bare host. Bare hosts, bare IPs (v4 or v6, whose colons make
// them ambiguous), and anything not in host:port form are returned unchanged. Scope
// is host/net based, so the port from a target like "10.0.188.136:3000" or
// "api.example.com:8080" is simply discarded rather than baked into the key.
func stripHostPort(v string) string {
	v = strings.TrimSpace(v)
	if host, _, err := net.SplitHostPort(v); err == nil {
		return host
	}
	return v
}

// ipToHostCIDR turns a bare IP into its single-host CIDR (/32 or /128). "" if invalid.
func ipToHostCIDR(ip string) string {
	ip = strings.TrimSpace(ip)
	p := net.ParseIP(ip)
	if p == nil {
		return ""
	}
	if p.To4() != nil {
		return ip + "/32"
	}
	return ip + "/128"
}

// Auto derives at most one scope from an explicitly supplied asset. Derived assets
// must not broaden the scope. The zero value means there is no scope to record.
func Auto(taskID int64, assetType, domain, rawURL, ip string) dto.TaskScope {
	if taskID <= 0 {
		return dto.TaskScope{}
	}
	switch assetType {
	case "root_domain":
		if d := db.DomainKey(domain); d != "" {
			return dto.TaskScope{TaskID: taskID, Kind: "root_domain", Domain: d}
		}
	case "subdomain":
		if d := db.DomainKey(domain); d != "" {
			return dto.TaskScope{TaskID: taskID, Kind: "subdomain", Domain: d}
		}
	case "service", "endpoint":
		host := domain
		if host == "" && rawURL != "" {
			if u, err := url.Parse(rawURL); err == nil {
				host = u.Hostname()
			}
		}
		host = db.DomainKey(host)
		if host != "" && net.ParseIP(host) == nil {
			return dto.TaskScope{TaskID: taskID, Kind: "subdomain", Domain: host}
		}
		// IP-literal host or no host → fall back to ip scope if we have one.
		if c := ipToHostCIDR(ip); c != "" {
			return dto.TaskScope{TaskID: taskID, Kind: "ip", Net: c}
		}
	case "ip":
		if c := ipToHostCIDR(ip); c != "" {
			return dto.TaskScope{TaskID: taskID, Kind: "ip", Net: c}
		}
	}
	return dto.TaskScope{}
}

// AddTask is shared by the task workspace and the agent. Use the caller's
// existing asset stores so company lookup and scope writes use the same database.
func AddTask(ctx context.Context, assets db.AssetStore, taskID int64, in dto.TaskScopeAddInput, source string) (dto.TaskScope, error) {
	kind, value, reason := in.Kind, in.Value, in.Reason
	if source == "" {
		source = "agent"
	}
	ts := dto.TaskScope{TaskID: taskID, Kind: kind, Source: source, Reason: reason}
	if taskID <= 0 {
		return ts, fmt.Errorf("需要 task_id")
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return ts, fmt.Errorf("value 不能为空")
	}
	switch kind {
	case "company":
		companies := assets.Companies()
		if companies == nil {
			return ts, fmt.Errorf("company store 未启用")
		}
		var comp *db.Company
		var err error
		if id, e := strconv.ParseInt(value, 10, 64); e == nil {
			comp, err = companies.GetCompany(id)
		} else {
			comp, err = companies.GetCompanyByName(value)
		}
		if err != nil {
			return ts, err
		}
		if comp == nil {
			return ts, fmt.Errorf("company 不存在: %s（先用 list_companies 确认，或建好企业）", value)
		}
		ts.CompanyID = &comp.ID
	case "root_domain":
		d := db.DomainKey(stripHostPort(value))
		root, _ := db.RootDomain(d)
		if root == "" {
			root = d
		}
		if root == "" {
			return ts, fmt.Errorf("无效根域: %s", value)
		}
		ts.Domain = root
	case "subdomain":
		d := db.DomainKey(stripHostPort(value))
		if d == "" {
			return ts, fmt.Errorf("无效子域: %s", value)
		}
		ts.Domain = d
	case "ip", "cidr":
		v := value
		if !strings.Contains(v, "/") {
			v = ipToHostCIDR(stripHostPort(v))
			ts.Kind = "ip"
		} else {
			ts.Kind = "cidr"
		}
		if v == "" {
			return ts, fmt.Errorf("无效 ip/cidr: %s", value)
		}
		if _, _, err := net.ParseCIDR(v); err != nil {
			return ts, fmt.Errorf("无效 ip/cidr: %s", value)
		}
		ts.Net = v
	case "icp", "keyword":
		parsed, err := parseScopeInput(dto.CompanyScopeInput{Kind: kind, Value: value})
		if err != nil {
			return ts, err
		}
		ts.Value = parsed.Value
	default:
		return ts, fmt.Errorf("不支持的 kind: %s（company/root_domain/subdomain/ip/cidr/icp/keyword）", kind)
	}
	if _, err := assets.TaskScopes().Upsert(ctx, ts); err != nil {
		return ts, err
	}
	return ts, nil
}
