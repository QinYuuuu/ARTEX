package notify

import (
	"context"
	"strings"
)

// 按快照顺序展示，跳过缺失、无名称和重复的资产。
func (n *delivery) assetNames(ctx context.Context, ids []int64) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	assets, err := n.store.Assets(ctx, ids)
	if err != nil {
		return nil, err
	}
	labels := make(map[int64]string, len(assets))
	for _, a := range assets {
		labels[a.ID] = assetDisplayName(a.Type, a.Domain, a.IP, a.URL, a.AppName, a.BundleID)
	}
	out := make([]string, 0, len(assets))
	for _, id := range ids {
		if label := labels[id]; label != "" {
			out = append(out, label)
			delete(labels, id)
		}
	}
	return out, nil
}

// assetDisplayName 按资产类型挑选最具辨识度的标识。
// 兜底返回空串，由调用方决定怎么呈现「名字取不到的资产」——本函数不臆造占位符，
// 否则「资产#42」这种噪音会混进推送消息里，读者还以为是真实域名。
func assetDisplayName(typ, domain, ip, url, appName, bundleID string) string {
	pick := func(vals ...string) string {
		for _, v := range vals {
			if strings.TrimSpace(v) != "" {
				return v
			}
		}
		return ""
	}
	switch typ {
	case "root_domain", "subdomain":
		return domain
	case "ip":
		return ip
	case "app":
		return pick(appName, bundleID)
	case "service", "endpoint":
		return pick(url, domain, ip)
	default:
		return pick(domain, ip, url, appName)
	}
}
