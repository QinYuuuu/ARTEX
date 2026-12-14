package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

// =====================================================================
// 统一资产表
// =====================================================================

// Asset is a row in the assets table.
type Asset struct {
	ID         int64   `json:"id"`
	Type       string  `json:"type"`
	CompanyID  *int64  `json:"company_id,omitempty"`
	TaskIDs    []int64 `bun:"task_ids" json:"task_ids"`
	Domain     string  `json:"domain,omitempty"`
	RootDomain string  `json:"root_domain,omitempty"`
	IP         string  `json:"ip,omitempty"`
	CSegment   string  `json:"c_segment,omitempty"`
	Port       *int    `json:"port,omitempty"`
	ICP        string  `json:"icp,omitempty"`
	// ip fields
	BoundDomains []string         `json:"bound_domains,omitempty"`
	OpenPorts    []map[string]any `json:"open_ports,omitempty"`
	// subdomain fields
	RecordType  string   `json:"record_type,omitempty"`
	RecordValue []string `json:"record_value,omitempty"`
	// app fields
	BundleID       string `json:"bundle_id,omitempty"`
	AppName        string `json:"app_name,omitempty"`
	Category       string `json:"category,omitempty"`
	AppDescription string `json:"app_description,omitempty"`
	AppICP         string `json:"app_icp,omitempty"`
	// service fields
	URL           string           `json:"url,omitempty"`
	ServiceType   string           `json:"service_type,omitempty"`
	ServiceName   string           `json:"service_name,omitempty"`
	FaviconMMH3   string           `json:"favicon_mmh3,omitempty"`
	StatusCode    *int             `json:"status_code,omitempty"`
	ContentLength *int64           `json:"content_length,omitempty"`
	PageTitle     string           `json:"page_title,omitempty"`
	Technologies  []string         `json:"technologies,omitempty"`
	Auth          []map[string]any `json:"auth,omitempty"`
	// endpoint fields
	Method string           `json:"method,omitempty"`
	Params []map[string]any `json:"params,omitempty"`
	// meta
	Extra             map[string]any `json:"extra,omitempty"`
	LastSeen          string         `json:"last_seen"`
	TaskSource        string         `json:"task_source,omitempty"`
	TaskSourceSummary string         `json:"task_source_summary,omitempty"`
	TaskSourceNodeID  *int64         `json:"task_source_node_id,omitempty"`
}

// AuthItem is one entry in the auth array.
type AuthItem struct {
	Type        string `json:"type,omitempty"`
	Username    string `json:"username,omitempty"`
	Password    string `json:"password,omitempty"`
	Token       string `json:"token,omitempty"`
	Description string `json:"description,omitempty"`
}

// ParamItem is one entry in the params array.
type ParamItem struct {
	Location string `json:"location"`
	Name     string `json:"name"`
	Value    string `json:"value,omitempty"`
	Type     string `json:"type,omitempty"`
}

// PortService is one entry in open_ports: {"port":22,"service":"ssh"}.
type PortService struct {
	Port    int    `json:"port"`
	Service string `json:"service,omitempty"`
}

// AssetStore owns asset persistence and task asset views. Callers borrow the
// store through this interface; connection and transaction state stay private.
type AssetStore interface {
	Companies() CompanyStore
	UpsertRootDomain(req UpsertRootDomainReq) (int64, error)
	UpsertIP(req UpsertIPReq) (int64, error)
	AppendIPPort(ipStr string, port int, serviceName string) error
	AppendIPBoundDomain(ipStr, domain string) error
	UpsertSubdomain(req UpsertSubdomainReq) (id int64, err error)
	UpsertApp(req UpsertAppReq) (int64, error)
	UpsertHTTPService(req UpsertHTTPServiceReq) (int64, error)
	UpsertOtherService(req UpsertOtherServiceReq) (int64, error)
	UpsertEndpoint(req UpsertEndpointReq) (int64, error)
	QueryByType(typ string, limit, offset int) ([]*Asset, error)
	CountByType(typ string) (int, error)
	QueryByCompany(companyID int64, typ string, limit, offset int) ([]*Asset, error)
	CountByCompany(companyID int64, typ string) (int, error)
	QueryByTask(taskID int64, typ string, limit, offset int) ([]*Asset, error)
	CountByTask(taskID int64, typ string) (int, error)
	CountsByTypeForTask(taskID int64) (map[string]int, error)
	DeleteByTaskID(taskID int64) (int64, error)
	HostsByTask(taskID int64) ([]string, error)
	HostsForTaskDeletion(taskID, explorationID int64) ([]string, error)
	GetByIDs(ids []int64) ([]*Asset, error)
	DeleteByCompanyID(companyID int64) (int64, error)
	DeleteByHost(host string) (map[string]int64, error)
	DeleteByIDs(ids []int64) (int64, error)
	CountsByType() (map[string]int, error)
	CountDSL(dsl, typ string, taskID int64) (int, error)
	QueryDSL(dsl, typ string, taskID int64, limit, offset int) ([]*Asset, error)
	QueryDSLInScope(dsl, typ string, taskID int64, limit, offset int) ([]*Asset, error)
	GetByIDsInScope(taskID int64, ids []int64) ([]*Asset, error)
	SetTaskAssetSource(taskID, assetID int64, source, summary string, sourceNodeID *int64) error
	RegisterTaskAssetScopes(scopes []dto.TaskScope) (dto.TaskAssetScopeMutation, error)
	AttachAssetsToTask(taskID int64, assetIDs []int64, sourceSummary string) (TaskAssetMutation, error)
	DetachAssetFromTask(taskID, assetID int64) (bool, error)
	IntentAssets(taskID int64) ([]IntentAsset, error)
	TaskScopes() TaskScopeStore
	CoverageEnabled(taskID int64) bool
	TaskCoverage(taskID, expID int64) (*Coverage, error)
	ListUntestedAssets(taskID, expID int64, typ string, limit, offset int) ([]CoverageAsset, int, error)
	BuildCoverageGraph(taskID, expID int64) (*CoverageGraphData, error)
	TaskCoverageWithSources(taskID int64) (*Coverage, error)
	ListUntestedAssetsWithSources(taskID int64, typ string, limit, offset int) ([]CoverageAsset, int, error)
	HostsByTaskWithSources(taskID int64) ([]string, error)
	ListTaskInterceptRules(taskID int64) ([]AssetInterceptRule, error)
	TaskInterceptRulesSplit(taskID int64) (block, allow []AssetInterceptRule, err error)
	CreateTaskInterceptRule(taskID int64, action, kind, pattern, note string, enabled bool) (AssetInterceptRule, error)
	UpdateTaskInterceptRule(taskID, ruleID int64, action, kind, pattern, note string, enabled bool) (AssetInterceptRule, error)
	DeleteTaskInterceptRule(taskID, ruleID int64) (bool, error)
	ToggleTaskInterceptRule(taskID, ruleID int64, enabled bool) error
	ListAssetInterceptRules() ([]AssetInterceptRule, error)
	CheckAssetsIntercept(taskID int64, ids []int64) ([]AssetInterceptHit, error)
	FindingMetaByNodeID(taskID int64) (map[int64]FindingMeta, error)
}

type assetStoreImpl struct {
	core bun.IDB
	// Only set on a transaction that already holds the attribution lock.
	scopeLocked bool
}

var _ AssetStore = (*assetStoreImpl)(nil)

// NewAssetStoreWithDB borrows an independently owned connection without opening
// another pool or initializing schema.
func NewAssetStoreWithDB(db *DB) AssetStore {
	if db == nil {
		return nil
	}
	return &assetStoreImpl{core: db.Core}
}

// NewAssetStore borrows the initialized shared connection.
func NewAssetStore() AssetStore {
	pg := GetDB()
	if pg == nil {
		return nil
	}
	return NewAssetStoreWithDB(pg)
}

// Assets returns an asset store borrowing this connection.
func (d *DB) Assets() AssetStore {
	return NewAssetStoreWithDB(d)
}

// Companies returns the company store associated with this asset store.
func (s *assetStoreImpl) Companies() CompanyStore { return &companyStoreImpl{core: s.core} }

// Nested writes use the same executor and never reacquire the advisory lock.
func (s *assetStoreImpl) withCompanyScopeMutation(fn func(*assetStoreImpl) (int64, error)) (int64, error) {
	var id int64
	err := withCompanyScopeLock(s.core, func(_ context.Context, tx bun.IDB) error {
		var err error
		id, err = fn(&assetStoreImpl{core: tx, scopeLocked: true})
		return err
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

// =====================================================================
// Helpers
// =====================================================================

// calcCSegment computes the /24 (IPv4) or /48 (IPv6) network for an IP string.
func calcCSegment(ipStr string) string {
	if ipStr == "" {
		return ""
	}
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return ""
	}
	if ip.To4() != nil {
		// IPv4 /24
		parts := strings.Split(ipStr, ".")
		if len(parts) == 4 {
			return parts[0] + "." + parts[1] + "." + parts[2] + ".0/24"
		}
		return ""
	}
	// IPv6 /48
	_, ipnet, err := net.ParseCIDR(ipStr + "/48")
	if err != nil {
		return ""
	}
	return ipnet.String()
}

// normalizeURL lowercases scheme and host, strips trailing slash from bare roots.
func normalizeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	s := u.String()
	if strings.HasSuffix(s, "/") && u.Path == "/" && u.RawQuery == "" {
		s = strings.TrimSuffix(s, "/")
	}
	return s
}

// parseURL extracts domain, port, service_name from a URL.
func parseURL(raw string) (domain string, port int, serviceName string) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", 0, ""
	}
	domain = strings.ToLower(u.Hostname())
	port = defaultPort(strings.ToLower(u.Scheme), u.Port())
	switch strings.ToLower(u.Scheme) {
	case "https":
		serviceName = "HTTPS"
	case "http":
		serviceName = "HTTP"
	default:
		serviceName = strings.ToUpper(u.Scheme)
	}
	return
}

func nullableInt(v int) interface{} {
	if v == 0 {
		return nil
	}
	return v
}

// =====================================================================
// UpsertRootDomain
// =====================================================================

// UpsertRootDomainReq is the input for UpsertRootDomain.
type UpsertRootDomainReq struct {
	Domain string
	ICP    string
	TaskID int64
}

// UpsertRootDomain idempotently inserts or merges a root domain asset.
func (s *assetStoreImpl) UpsertRootDomain(req UpsertRootDomainReq) (int64, error) {
	domain := DomainKey(req.Domain)
	if domain == "" {
		return 0, fmt.Errorf("domain is required")
	}
	if !s.scopeLocked {
		return s.withCompanyScopeMutation(func(scoped *assetStoreImpl) (int64, error) {
			return scoped.UpsertRootDomain(req)
		})
	}
	companyID, err := s.Companies().ResolveCompanyWithICP(domain, "", req.ICP)
	if err != nil {
		return 0, err
	}

	q := s.assetUpsert(req.TaskID, companyID, map[string]any{
		"type": "root_domain", "domain": domain, "root_domain": domain, "icp": assetText(req.ICP),
	}, "(domain) WHERE type = 'root_domain'")
	var id int64
	err = mergeAssetFields(q, "icp").Set("extra = assets.extra || EXCLUDED.extra").Scan(context.Background(), &id)
	return id, err
}

// ErrAssetIPInvalid marks a non-address value in an asset's ip field. Both
// insert_assets and the asset API report it per item with the item index, so one
// bad entry never costs the rest of the batch.
var ErrAssetIPInvalid = errors.New("invalid asset ip")

// ValidateAssetIP keeps hostnames out of assets.ip. Network attribution casts
// that column to inet (see try_inet in schema.sql), so a hostname stored here is
// silently invisible to every IP/CIDR scope rule — the asset simply never gets
// attributed and nobody can tell why. The message states the fix rather than
// just the fault, so an agent can correct the item on its next turn. An empty
// value is accepted: the ip field is optional for service and endpoint assets.
func ValidateAssetIP(value string) error {
	if value == "" || net.ParseIP(value) != nil {
		return nil
	}
	return fmt.Errorf(
		"%w: ip 必须是 IPv4/IPv6 地址，收到 %q。若这是主机名，请改用 type=subdomain 并填 domain 字段；"+
			"若确实要登记地址，请先解析出 A/AAAA 记录，再用解析出的地址填 ip",
		ErrAssetIPInvalid, value)
}

// =====================================================================
// UpsertIP
// =====================================================================

// UpsertIPReq is the input for UpsertIP.
type UpsertIPReq struct {
	IP           string
	BoundDomains []string
	OpenPorts    []PortService
	TaskID       int64
}

// UpsertIP idempotently inserts or merges an IP asset.
func (s *assetStoreImpl) UpsertIP(req UpsertIPReq) (int64, error) {
	if req.IP == "" {
		return 0, fmt.Errorf("ip is required")
	}
	if err := ValidateAssetIP(req.IP); err != nil {
		return 0, err
	}
	if !s.scopeLocked {
		return s.withCompanyScopeMutation(func(scoped *assetStoreImpl) (int64, error) {
			return scoped.UpsertIP(req)
		})
	}
	cseg := calcCSegment(req.IP)
	companyID, err := s.Companies().ResolveCompanyWithICP("", req.IP, "")
	if err != nil {
		return 0, err
	}

	ports, err := assetJSONElements(req.OpenPorts)
	if err != nil {
		return 0, err
	}
	q := s.assetUpsert(req.TaskID, companyID, map[string]any{
		"type": "ip", "ip": req.IP, "c_segment": assetText(cseg), "bound_domains": req.BoundDomains, "open_ports": ports,
	}, "(ip) WHERE type = 'ip'")
	var id int64
	err = q.Set("bound_domains = ARRAY(SELECT DISTINCT unnest(assets.bound_domains || EXCLUDED.bound_domains))").
		Set(mergeAssetPorts, bun.Safe("EXCLUDED.open_ports")).
		Set("c_segment = COALESCE(assets.c_segment, EXCLUDED.c_segment)").Scan(context.Background(), &id)
	return id, err
}

// AppendIPPort appends a {port, service} entry to an existing IP asset's open_ports.
func (s *assetStoreImpl) AppendIPPort(ipStr string, port int, serviceName string) error {
	if ipStr == "" || port == 0 {
		return nil
	}
	if err := postgresTextError(ipStr); err != nil {
		return err
	}
	entry, err := json.Marshal(PortService{Port: port, Service: serviceName})
	if err != nil {
		return err
	}
	_, err = s.core.NewUpdate().Table("assets").
		Set(mergeAssetPorts, bun.SafeQuery("ARRAY[?::jsonb]", string(entry))).
		Set("last_seen = now()").Where("type = 'ip' AND ip = ?", ipStr).Exec(context.Background())
	return err
}

// AppendIPBoundDomain appends a domain to an existing IP asset's bound_domains.
func (s *assetStoreImpl) AppendIPBoundDomain(ipStr, domain string) error {
	if ipStr == "" || domain == "" {
		return nil
	}
	if err := postgresTextError(ipStr, domain); err != nil {
		return err
	}
	_, err := s.core.NewUpdate().Table("assets").
		Set("bound_domains = ARRAY(SELECT DISTINCT unnest(bound_domains || ARRAY[?::text]))", domain).
		Set("last_seen = now()").Where("type = 'ip' AND ip = ?", ipStr).Exec(context.Background())
	return err
}

// =====================================================================
// UpsertSubdomain
// =====================================================================

// UpsertSubdomainReq is the input for UpsertSubdomain.
type UpsertSubdomainReq struct {
	Domain      string
	RecordType  string
	RecordValue []string
	ICP         string
	TaskID      int64
}

// UpsertSubdomain idempotently inserts or merges a subdomain asset and triggers
// side effects: root_domain upsert + IP bound_domains update.
func (s *assetStoreImpl) UpsertSubdomain(req UpsertSubdomainReq) (id int64, err error) {
	domain := DomainKey(req.Domain)
	if domain == "" {
		return 0, fmt.Errorf("domain is required")
	}
	if !s.scopeLocked {
		return s.withCompanyScopeMutation(func(scoped *assetStoreImpl) (int64, error) {
			return scoped.UpsertSubdomain(req)
		})
	}

	rootDomain, _ := RootDomain(domain)
	if rootDomain == "" {
		rootDomain = domain
	}

	// Resolve by root domain first, then the asset's exact normalized ICP.
	companyID, err := s.Companies().ResolveCompanyWithICP(rootDomain, "", req.ICP)
	if err != nil {
		return 0, err
	}

	// side effect 1: ensure root domain exists
	_, _ = s.UpsertRootDomain(UpsertRootDomainReq{
		Domain: rootDomain,
		TaskID: req.TaskID,
	})

	// side effect 2: if A/AAAA record, upsert each IP + bind domain.
	// RecordValue is []string; each element may itself be comma-separated (legacy).
	var ipStr string // first valid IP, used for the subdomain row itself
	if req.RecordType == "A" || req.RecordType == "AAAA" {
		for _, rv := range req.RecordValue {
			for _, part := range strings.Split(rv, ",") {
				candidate := strings.TrimSpace(part)
				if candidate == "" || net.ParseIP(candidate) == nil {
					continue
				}
				if ipStr == "" {
					ipStr = candidate
				}
				_, _ = s.UpsertIP(UpsertIPReq{
					IP:           candidate,
					BoundDomains: []string{domain},
					TaskID:       req.TaskID,
				})
			}
		}
	}

	cseg := calcCSegment(ipStr)
	if companyID == nil && ipStr != "" {
		companyID, _ = s.Companies().ResolveCompanyWithICP("", ipStr, "")
	}

	q := s.assetUpsert(req.TaskID, companyID, map[string]any{
		"type": "subdomain", "domain": domain, "root_domain": rootDomain, "record_type": req.RecordType,
		"record_value": req.RecordValue, "ip": assetText(ipStr), "c_segment": assetText(cseg), "icp": assetText(req.ICP),
	}, "(domain, COALESCE(record_type,'')) WHERE type = 'subdomain'")
	err = mergeAssetFields(q, "ip", "c_segment", "icp").
		Set("record_value = ARRAY(SELECT DISTINCT unnest(assets.record_value || EXCLUDED.record_value))").
		Set("extra = assets.extra || EXCLUDED.extra").Scan(context.Background(), &id)
	return id, err
}

// =====================================================================
// UpsertApp
// =====================================================================

// UpsertAppReq is the input for UpsertApp.
type UpsertAppReq struct {
	Name        string
	BundleID    string
	Category    string
	Description string
	ICP         string
	CompanyID   *int64 // explicit override; nil = exact ICP auto-attribution when available
	TaskID      int64
}

// UpsertApp idempotently inserts or merges an app asset.
func (s *assetStoreImpl) UpsertApp(req UpsertAppReq) (int64, error) {
	if req.Name == "" {
		return 0, fmt.Errorf("app name is required")
	}
	if !s.scopeLocked {
		return s.withCompanyScopeMutation(func(scoped *assetStoreImpl) (int64, error) {
			return scoped.UpsertApp(req)
		})
	}

	companyID := req.CompanyID
	source := "explicit"
	if companyID == nil {
		var err error
		companyID, err = s.Companies().ResolveCompanyWithICP("", "", req.ICP)
		if err != nil {
			return 0, err
		}
		source = "scope"
	}
	conflict := "(app_name) WHERE type = 'app' AND bundle_id IS NULL"
	if req.BundleID != "" {
		conflict = "(bundle_id) WHERE type = 'app' AND bundle_id IS NOT NULL"
	}
	q := s.assetUpsert(req.TaskID, companyID, map[string]any{
		"type": "app", "bundle_id": assetText(req.BundleID), "app_name": req.Name,
		"category": assetText(req.Category), "app_description": assetText(req.Description),
		"app_icp": assetText(req.ICP), "company_source": source,
	}, conflict)
	if req.BundleID != "" {
		mergeAssetFields(q, "app_name")
	}
	var id int64
	err := mergeAssetFields(q, "category", "app_description", "app_icp").Scan(context.Background(), &id)
	return id, err
}

// =====================================================================
// UpsertHTTPService
// =====================================================================

// UpsertHTTPServiceReq is the input for UpsertHTTPService.
type UpsertHTTPServiceReq struct {
	URL           string
	Technologies  []string
	StatusCode    *int
	ContentLength *int64
	PageTitle     string
	FaviconMMH3   string
	Auth          []map[string]any
	IP            string // optional, from async DNS
	TaskID        int64
}

// UpsertHTTPService inserts or merges an HTTP service asset. Domain, port,
// service_name, and root_domain are auto-extracted from URL.
func (s *assetStoreImpl) UpsertHTTPService(req UpsertHTTPServiceReq) (int64, error) {
	if req.URL == "" {
		return 0, fmt.Errorf("url is required")
	}
	if err := ValidateAssetIP(req.IP); err != nil {
		return 0, err
	}
	if !s.scopeLocked {
		return s.withCompanyScopeMutation(func(scoped *assetStoreImpl) (int64, error) {
			return scoped.UpsertHTTPService(req)
		})
	}
	normURL := normalizeURL(req.URL)
	domain, port, serviceName := parseURL(normURL)
	rootDomain, _ := RootDomain(domain)
	if rootDomain == "" {
		rootDomain = domain
	}

	cseg := calcCSegment(req.IP)
	companyID, err := s.Companies().ResolveCompanyWithICP(rootDomain, req.IP, "")
	if err != nil {
		return 0, err
	}

	auth, err := assetJSONElements(req.Auth)
	if err != nil {
		return 0, err
	}
	q := s.assetUpsert(req.TaskID, companyID, map[string]any{
		"type": "service", "url": normURL, "service_type": "http", "service_name": serviceName,
		"domain": assetText(domain), "ip": assetText(req.IP), "port": nullableInt(port), "root_domain": rootDomain,
		"c_segment": assetText(cseg), "favicon_mmh3": assetText(req.FaviconMMH3), "technologies": req.Technologies,
		"status_code": req.StatusCode, "content_length": req.ContentLength, "page_title": assetText(req.PageTitle), "auth": auth,
	}, "(url) WHERE type = 'service' AND service_type = 'http'")
	var id int64
	err = mergeAssetFields(q, "status_code", "content_length", "page_title", "favicon_mmh3", "ip", "c_segment").
		Set("technologies = ARRAY(SELECT DISTINCT unnest(assets.technologies || EXCLUDED.technologies))").
		Set(mergeAssetAuth).Scan(context.Background(), &id)
	if err != nil {
		return 0, err
	}

	// side effects: register root_domain + subdomain as their own assets too
	s.linkHostAssets(domain, rootDomain, req.TaskID)
	if req.IP != "" {
		var boundDomains []string
		if domain != "" {
			boundDomains = []string{domain}
		}
		var openPorts []PortService
		if port > 0 {
			openPorts = []PortService{{Port: port, Service: serviceName}}
		}
		_, _ = s.UpsertIP(UpsertIPReq{
			IP:           req.IP,
			BoundDomains: boundDomains,
			OpenPorts:    openPorts,
			TaskID:       req.TaskID,
		})
	}
	return id, nil
}

// =====================================================================
// UpsertOtherService
// =====================================================================

// UpsertOtherServiceReq is the input for UpsertOtherService.
type UpsertOtherServiceReq struct {
	Domain      string // domain or ip required
	IP          string
	Port        int
	ServiceName string
	Auth        []map[string]any
	TaskID      int64
}

// UpsertOtherService inserts or merges a non-HTTP service asset.
func (s *assetStoreImpl) UpsertOtherService(req UpsertOtherServiceReq) (int64, error) {
	if req.Domain == "" && req.IP == "" {
		return 0, fmt.Errorf("domain or ip is required")
	}
	if err := ValidateAssetIP(req.IP); err != nil {
		return 0, err
	}
	if req.Port == 0 {
		return 0, fmt.Errorf("port is required")
	}
	if req.ServiceName == "" {
		return 0, fmt.Errorf("service_name is required")
	}
	if !s.scopeLocked {
		return s.withCompanyScopeMutation(func(scoped *assetStoreImpl) (int64, error) {
			return scoped.UpsertOtherService(req)
		})
	}
	// normalize service_name (lowercase) so the (domain,ip,port,service_name)
	// dedup key doesn't split "SSH" and "ssh" into separate rows.
	serviceName := strings.ToLower(strings.TrimSpace(req.ServiceName))

	domain := DomainKey(req.Domain)
	var rootDomain string
	if domain != "" {
		rootDomain, _ = RootDomain(domain)
		if rootDomain == "" {
			rootDomain = domain
		}
	}

	cseg := calcCSegment(req.IP)
	companyID, err := s.Companies().ResolveCompanyWithICP(rootDomain, req.IP, "")
	if err != nil {
		return 0, err
	}

	auth, err := assetJSONElements(req.Auth)
	if err != nil {
		return 0, err
	}
	q := s.assetUpsert(req.TaskID, companyID, map[string]any{
		"type": "service", "service_type": "other", "service_name": serviceName, "domain": assetText(domain),
		"ip": assetText(req.IP), "port": req.Port, "root_domain": assetText(rootDomain), "c_segment": assetText(cseg), "auth": auth,
	}, "(COALESCE(domain,''), COALESCE(ip,''), port, service_name) WHERE type = 'service' AND service_type = 'other'")
	var id int64
	err = mergeAssetFields(q, "domain", "ip", "c_segment").Set(mergeAssetAuth).Scan(context.Background(), &id)
	if err != nil {
		return 0, err
	}

	// side effects
	if req.IP != "" && req.Port > 0 {
		var boundDomains []string
		if domain != "" {
			boundDomains = []string{domain}
		}
		_, _ = s.UpsertIP(UpsertIPReq{
			IP:           req.IP,
			BoundDomains: boundDomains,
			OpenPorts:    []PortService{{Port: req.Port, Service: serviceName}},
			TaskID:       req.TaskID,
		})
	}
	s.linkHostAssets(domain, rootDomain, req.TaskID)
	return id, nil
}

// linkHostAssets ensures a service/endpoint's host is also registered as its own
// root_domain and (when it's a real subdomain, not the apex or an IP) subdomain
// asset — so those asset types stay populated and can anchor task scope. Best-effort.
func (s *assetStoreImpl) linkHostAssets(domain, rootDomain string, taskID int64) {
	if rootDomain != "" {
		_, _ = s.UpsertRootDomain(UpsertRootDomainReq{Domain: rootDomain, TaskID: taskID})
	}
	if domain != "" && domain != rootDomain && net.ParseIP(domain) == nil {
		_, _ = s.UpsertSubdomain(UpsertSubdomainReq{Domain: domain, TaskID: taskID})
	}
}

// =====================================================================
// UpsertEndpoint
// =====================================================================

// UpsertEndpointReq is the input for UpsertEndpoint.
type UpsertEndpointReq struct {
	URL    string
	Method string
	Params []map[string]any
	IP     string // optional
	TaskID int64
}

// UpsertEndpoint inserts or merges an endpoint asset. Domain, port, root_domain
// are auto-extracted from the URL.
func (s *assetStoreImpl) UpsertEndpoint(req UpsertEndpointReq) (int64, error) {
	if req.URL == "" {
		return 0, fmt.Errorf("url is required")
	}
	if req.Method == "" {
		return 0, fmt.Errorf("method is required")
	}
	if err := ValidateAssetIP(req.IP); err != nil {
		return 0, err
	}
	if !s.scopeLocked {
		return s.withCompanyScopeMutation(func(scoped *assetStoreImpl) (int64, error) {
			return scoped.UpsertEndpoint(req)
		})
	}
	method := strings.ToUpper(req.Method)
	normURL := normalizeURL(req.URL)
	domain, port, _ := parseURL(normURL)
	rootDomain, _ := RootDomain(domain)
	if rootDomain == "" {
		rootDomain = domain
	}

	cseg := calcCSegment(req.IP)
	companyID, err := s.Companies().ResolveCompanyWithICP(rootDomain, req.IP, "")
	if err != nil {
		return 0, err
	}

	params, err := assetJSONElements(req.Params)
	if err != nil {
		return 0, err
	}
	q := s.assetUpsert(req.TaskID, companyID, map[string]any{
		"type": "endpoint", "url": normURL, "method": method, "domain": assetText(domain),
		"ip": assetText(req.IP), "port": nullableInt(port), "root_domain": assetText(rootDomain), "c_segment": assetText(cseg), "params": params,
	}, "(url, method) WHERE type = 'endpoint'")
	var id int64
	err = mergeAssetFields(q, "ip", "c_segment").Set(`params = ARRAY(
		SELECT DISTINCT ON ((elem->>'location'),(elem->>'name')) elem
		FROM unnest(assets.params || EXCLUDED.params) AS elem
		ORDER BY (elem->>'location'),(elem->>'name'),elem::text DESC
	)`).Scan(context.Background(), &id)
	if err != nil {
		return 0, err
	}
	// side effects: endpoint previously registered none — register its host as
	// root_domain + subdomain(+IP) so those asset types get populated too.
	s.linkHostAssets(domain, rootDomain, req.TaskID)
	if req.IP != "" {
		_, _ = s.UpsertIP(UpsertIPReq{IP: req.IP, TaskID: req.TaskID})
	}
	return id, nil
}

// DeleteByTaskID removes assets owned only by taskID and detaches taskID from
// assets shared with other tasks. Full task deletion uses the coordinated
// transaction in DeleteTaskCascadePrepared; this method remains for callers
// that explicitly manage only asset associations.
func (s *assetStoreImpl) DeleteByTaskID(taskID int64) (int64, error) {
	ctx := context.Background()
	res, err := s.core.NewDelete().Table("assets").Where("task_ids = ARRAY[?]::bigint[]", taskID).Exec(ctx)
	if err != nil {
		return 0, err
	}
	deleted, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	_, err = s.core.NewUpdate().Table("assets").Set("task_ids = array_remove(task_ids, ?::bigint)", taskID).
		Where("? = ANY(task_ids)", taskID).Exec(ctx)
	return deleted, err
}

// DeleteByCompanyID hard-deletes all assets belonging to a company. Returns rows deleted.
func (s *assetStoreImpl) DeleteByCompanyID(companyID int64) (int64, error) {
	res, err := s.core.NewDelete().Table("assets").Where("company_id = ?", companyID).Exec(context.Background())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// DeleteByHost hard-deletes every asset whose host exactly matches the given value:
// root_domain / subdomain / service / endpoint (they carry the host in domain or
// root_domain) plus an ip asset and its services/endpoints (ip column). The host is
// normalized the same way it is stored (DomainKey: lowercase/trim/strip trailing dot)
// so matching is exact, not fuzzy. Passing a root domain also removes its subdomains
// and their services/endpoints (they carry root_domain = that host); passing a
// subdomain/IP removes only that host's own assets. Referencing exploration_anchors
// rows are cleaned by ON DELETE CASCADE. Returns rows deleted, grouped by type.
func (s *assetStoreImpl) DeleteByHost(host string) (map[string]int64, error) {
	h := DomainKey(host)
	if h == "" {
		return nil, fmt.Errorf("host is required")
	}
	if err := postgresTextError(h); err != nil {
		return nil, err
	}
	var types []string
	err := s.core.NewDelete().Table("assets").Where("domain = ?0 OR root_domain = ?0 OR ip = ?0", h).
		Returning("type").Scan(context.Background(), &types)
	if err != nil {
		return nil, err
	}
	counts := map[string]int64{}
	for _, typ := range types {
		counts[typ]++
	}
	return counts, nil
}

// DeleteByIDs hard-deletes assets by their IDs. Returns the number of rows deleted.
func (s *assetStoreImpl) DeleteByIDs(ids []int64) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	res, err := s.core.NewDelete().Table("assets").Where("id = ANY(?::bigint[])", pgdialect.Array(ids)).Exec(context.Background())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// PostgreSQL text arrays have a fixed shape. JSONB values can also contain
// legacy non-object entries, which the original reader decoded best-effort.
type assetReadRow struct {
	*Asset
	RawPorts  []byte
	RawAuth   []byte
	RawParams []byte
	RawExtra  []byte
}

func (s *assetStoreImpl) readAssets(q *bun.SelectQuery, taskID int64) ([]*Asset, error) {
	// The link key is (task_id, asset_id), so the join preserves page sizes.
	// A scope match can exist without a direct link to the current task.
	if taskID > 0 {
		q.Join("LEFT JOIN task_asset_links AS link ON link.asset_id = assets.id AND link.task_id = ?", taskID).
			ColumnExpr("link.source AS task_source, link.source_summary AS task_source_summary").
			ColumnExpr("link.source_node_id AS task_source_node_id")
	}
	var rows []assetReadRow
	err := q.Column("id", "type", "company_id", "domain", "root_domain", "ip", "port", "icp",
		"record_type", "bundle_id", "app_name", "category", "app_description", "app_icp",
		"url", "service_type", "service_name", "favicon_mmh3", "status_code", "content_length",
		"page_title", "method").
		ColumnExpr("c_segment::text AS c_segment, last_seen::text AS last_seen").
		ColumnExpr("array_to_json(task_ids) AS task_ids, array_to_json(record_value) AS record_value").
		ColumnExpr("array_to_json(bound_domains) AS bound_domains, array_to_json(technologies) AS technologies").
		ColumnExpr("array_to_json(open_ports) AS raw_ports, array_to_json(auth) AS raw_auth").
		ColumnExpr("array_to_json(params) AS raw_params, extra AS raw_extra").
		Scan(context.Background(), &rows)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	assets := make([]*Asset, len(rows))
	for i := range rows {
		r := &rows[i]
		_ = json.Unmarshal(r.RawPorts, &r.OpenPorts)
		_ = json.Unmarshal(r.RawAuth, &r.Auth)
		_ = json.Unmarshal(r.RawParams, &r.Params)
		_ = json.Unmarshal(r.RawExtra, &r.Extra)
		assets[i] = r.Asset
	}
	return assets, nil
}

func filterAssetType(q *bun.SelectQuery, typ string) *bun.SelectQuery {
	if err := postgresTextError(typ); err != nil {
		return q.Err(err)
	}
	return q.Where("type = ?", typ)
}

func (s *assetStoreImpl) selectAssets(typ string) *bun.SelectQuery {
	q := s.core.NewSelect().Table("assets")
	if typ != "" {
		filterAssetType(q, typ)
	}
	return q
}

// A nonpositive limit leaves company and task views unbounded. Type and
// DSL queries supply their own default before applying the same ordering.
func assetPage(q *bun.SelectQuery, limit, offset int) *bun.SelectQuery {
	q.Order("assets.last_seen DESC", "assets.id DESC")
	if limit > 0 {
		q.Limit(limit)
	}
	if offset > 0 {
		q.Offset(offset)
	}
	return q
}

func (s *assetStoreImpl) QueryByType(typ string, limit, offset int) ([]*Asset, error) {
	if limit <= 0 {
		limit = 50
	}
	q := filterAssetType(s.core.NewSelect().Table("assets"), typ)
	return s.readAssets(assetPage(q, limit, offset), 0)
}

func (s *assetStoreImpl) CountByType(typ string) (int, error) {
	return filterAssetType(s.core.NewSelect().Table("assets"), typ).Count(context.Background())
}

func (s *assetStoreImpl) QueryByCompany(companyID int64, typ string, limit, offset int) ([]*Asset, error) {
	q := s.selectAssets(typ).Where("company_id = ?", companyID)
	return s.readAssets(assetPage(q, limit, offset), 0)
}

func (s *assetStoreImpl) CountByCompany(companyID int64, typ string) (int, error) {
	return s.selectAssets(typ).Where("company_id = ?", companyID).Count(context.Background())
}

func (s *assetStoreImpl) QueryByTask(taskID int64, typ string, limit, offset int) ([]*Asset, error) {
	q := s.selectAssets(typ).Where("? = ANY(task_ids)", taskID)
	return s.readAssets(assetPage(q, limit, offset), taskID)
}

func (s *assetStoreImpl) CountByTask(taskID int64, typ string) (int, error) {
	return s.selectAssets(typ).Where("? = ANY(task_ids)", taskID).Count(context.Background())
}

func (s *assetStoreImpl) CountsByTypeForTask(taskID int64) (map[string]int, error) {
	return assetTypeCounts(s.selectAssets("").Where("? = ANY(task_ids)", taskID))
}

func (s *assetStoreImpl) CountsByType() (map[string]int, error) {
	return assetTypeCounts(s.selectAssets(""))
}

func assetTypeCounts(q *bun.SelectQuery) (map[string]int, error) {
	var rows []struct {
		Type  string
		Total int
	}
	err := q.Column("type").ColumnExpr("count(*) AS total").Group("type").Scan(context.Background(), &rows)
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int, len(rows))
	for _, row := range rows {
		counts[row.Type] = row.Total
	}
	return counts, nil
}

// GetByIDs returns matching rows once each, newest first.
func (s *assetStoreImpl) GetByIDs(ids []int64) ([]*Asset, error) {
	return s.GetByIDsInScope(0, ids)
}

func (s *assetStoreImpl) GetByIDsInScope(taskID int64, ids []int64) ([]*Asset, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	q := s.selectAssets("").Where("id = ANY(?::bigint[])", pgdialect.Array(ids))
	if taskID > 0 {
		s.inDeclaredScope(q, taskID)
		assetPage(q, 0, 0)
	} else {
		q.Order("assets.last_seen DESC")
	}
	return s.readAssets(q, taskID)
}

// Bind DSL arguments locally to their predicate. Bun groups it independently
// of the type and task constraints, including when the root expression is OR.
func (s *assetStoreImpl) selectDSL(dsl, typ string, taskID int64) (*bun.SelectQuery, error) {
	node, err := ParseDSL(dsl)
	if err != nil {
		return nil, err
	}
	where, args, err := buildDSLWhere(node)
	if err != nil {
		return nil, err
	}
	if err := postgresTextError(dsl); err != nil {
		return nil, err
	}
	q := s.selectAssets(typ).Where(where, args...)
	if taskID > 0 {
		q.Where("? = ANY(task_ids)", taskID)
	}
	return q, nil
}

func (s *assetStoreImpl) CountDSL(dsl, typ string, taskID int64) (int, error) {
	q, err := s.selectDSL(dsl, typ, taskID)
	if err != nil {
		return 0, err
	}
	return q.Count(context.Background())
}

func (s *assetStoreImpl) QueryDSL(dsl, typ string, taskID int64, limit, offset int) ([]*Asset, error) {
	q, err := s.selectDSL(dsl, typ, taskID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}
	return s.readAssets(assetPage(q, limit, offset), taskID)
}

// Declared scope includes direct sources and is independent of task_ids.
func (s *assetStoreImpl) QueryDSLInScope(dsl, typ string, taskID int64, limit, offset int) ([]*Asset, error) {
	q, err := s.selectDSL(dsl, typ, 0)
	if err != nil {
		return nil, err
	}
	if taskID > 0 {
		s.inDeclaredScope(q, taskID)
	}
	if limit <= 0 {
		limit = 50
	}
	return s.readAssets(assetPage(q, limit, offset), taskID)
}

// Borrow a caller's transaction without creating a nested transaction or
// savepoint. The outer owner remains responsible for commit and rollback.
func withAssetTx(core bun.IDB, fn func(context.Context, bun.IDB) error) error {
	ctx := context.Background()
	switch core.(type) {
	case bun.Tx, *bun.Tx:
		return fn(ctx, core)
	}
	return core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		return fn(ctx, tx)
	})
}

func assetText(value string) any {
	if value == "" {
		return nil
	}
	return value
}

// PostgreSQL infers the array type from the destination column. Encode each
// JSONB element separately, then let the dialect escape the array literal.
func assetJSONElements[T any](items []T) ([]string, error) {
	out := make([]string, len(items))
	for i, item := range items {
		data, err := json.Marshal(item)
		if err != nil {
			return nil, err
		}
		out[i] = string(data)
	}
	return out, nil
}

// All asset types share task membership, attribution precedence and last_seen.
// The caller supplies the exact partial-index conflict target and type-specific
// merges. These expressions run on the conflicting row in PostgreSQL.
func (s *assetStoreImpl) assetUpsert(taskID int64, companyID *int64, values map[string]any, conflict string) *bun.InsertQuery {
	q := s.core.NewInsert().Table("assets")
	ids := []int64{}
	if taskID > 0 {
		ids = append(ids, taskID)
	}
	values["task_ids"] = pgdialect.Array(ids)
	values["company_id"] = companyID
	if _, ok := values["company_source"]; !ok {
		values["company_source"] = "scope"
	}
	for key, value := range values {
		switch v := value.(type) {
		case string:
			if err := postgresTextError(v); err != nil {
				return q.Err(err)
			}
		case []string:
			if err := postgresTextError(v...); err != nil {
				return q.Err(err)
			}
			if v == nil {
				v = []string{}
			}
			values[key] = pgdialect.Array(v)
		}
	}
	return q.Model(&values).On("CONFLICT " + conflict + " DO UPDATE").
		Set(`company_id = CASE
			WHEN EXCLUDED.company_source = 'explicit' THEN EXCLUDED.company_id
			WHEN assets.company_source = 'explicit' AND assets.company_id IS NOT NULL THEN assets.company_id
			ELSE COALESCE(EXCLUDED.company_id, assets.company_id)
		END`).
		Set(`company_source = CASE
			WHEN EXCLUDED.company_source = 'explicit' THEN 'explicit'
			WHEN assets.company_source = 'explicit' AND assets.company_id IS NOT NULL THEN 'explicit'
			WHEN EXCLUDED.company_id IS NOT NULL THEN 'scope'
			ELSE assets.company_source
		END`).
		Set("task_ids = ARRAY(SELECT DISTINCT unnest(assets.task_ids || EXCLUDED.task_ids))").
		Set("last_seen = now()").
		Returning("id")
}

// mergeAssetFields retains the existing value when the new field is NULL.
func mergeAssetFields(q *bun.InsertQuery, columns ...string) *bun.InsertQuery {
	for _, column := range columns {
		q.Set("?0 = COALESCE(EXCLUDED.?0, assets.?0)", bun.Ident(column))
	}
	return q
}

const mergeAssetPorts = `open_ports = ARRAY(
	SELECT DISTINCT ON ((elem->>'port')::int) elem
	FROM unnest(assets.open_ports || ?) AS elem
	ORDER BY (elem->>'port')::int,
		CASE WHEN elem->>'service' IS NOT NULL AND elem->>'service' <> '' THEN 0 ELSE 1 END
)`

const mergeAssetAuth = `auth = ARRAY(
	SELECT DISTINCT ON (elem::text) elem FROM unnest(assets.auth || EXCLUDED.auth) AS elem
)`
