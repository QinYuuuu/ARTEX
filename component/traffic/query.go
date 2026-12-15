package traffic

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
)

const maxBlobRead = 8 * 1024

func (s *service) Search(ctx context.Context, q dto.TrafficSearch) ([]dto.TrafficMatch, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	host, port, err := normalizeSearchHost(q.Host)
	if err != nil {
		return nil, err
	}
	if q.Limit <= 0 {
		q.Limit = 3
	}
	rows, err := s.exchanges.Query(host, port, q.Contains, q.BodyContains, max(0, q.Page), min(10, q.Limit))
	if err != nil {
		return nil, err
	}
	out := make([]dto.TrafficMatch, 0, len(rows))
	for _, r := range rows {
		out = append(out, dto.TrafficMatch{ID: r.ID, Method: r.Method, URL: r.URL, Status: r.Status, RespLen: r.RespLen})
	}
	return out, nil
}

func (s *service) BlobRange(ctx context.Context, hash string, offset, length int64) (dto.TrafficChunk, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.TrafficChunk{}, err
	}
	if length <= 0 || length > maxBlobRead {
		length = maxBlobRead
	}
	data, total, err := s.files.ReadBlobRange(hash, offset, length)
	return dto.TrafficChunk{Data: data, Total: total}, err
}

// normalizeSearchHost accepts the forms agents commonly have at hand while
// keeping the stored host (URL.Hostname()) as the canonical host key. A port,
// when supplied, is applied to the URL authority so captures from different
// services on the same IP cannot be mixed.
func normalizeSearchHost(raw string) (host, port string, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", errors.New("host 为必填参数：请指定裸主机、主机:端口或完整 URL，避免全库扫描。")
	}
	if strings.Contains(raw, "://") {
		u, parseErr := url.Parse(raw)
		if parseErr != nil || u.Host == "" {
			return "", "", fmt.Errorf("无法解析 host：%q", raw)
		}
		host, port = u.Hostname(), u.Port()
	} else if h, p, splitErr := net.SplitHostPort(raw); splitErr == nil {
		host, port = h, p
	} else if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") {
		host = strings.TrimSuffix(strings.TrimPrefix(raw, "["), "]")
	} else {
		host = raw
	}
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "" {
		return "", "", fmt.Errorf("无法解析 host：%q", raw)
	}
	if port != "" {
		p, parseErr := strconv.Atoi(port)
		if parseErr != nil || p < 1 || p > 65535 {
			return "", "", fmt.Errorf("端口无效：%q", port)
		}
		port = strconv.Itoa(p)
	}
	return strings.ToLower(host), port, nil
}
