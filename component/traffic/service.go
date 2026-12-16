// Package traffic owns captured-traffic management use cases.
package traffic

import (
	"context"
	"strings"
	"time"

	"github.com/Autumn-27/artex/builder/store/database/sqlite"
	trafficfile "github.com/Autumn-27/artex/builder/store/file/traffic"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	trafficruntime "github.com/Autumn-27/artex/internal/runtime/traffic"
)

type service struct {
	exchanges sqlite.ExchangeReader
	files     trafficfile.Reader
	recorder  trafficruntime.Recorder
	proxy     trafficruntime.Proxy
	downloads trafficruntime.Downloads
}

var _ component.Traffic = (*service)(nil)

func New(cfg *config.Config) (component.Traffic, error) {
	runtime, err := trafficruntime.Lookup(cfg)
	if err != nil {
		return nil, err
	}
	s := &service{proxy: runtime, downloads: trafficruntime.Get()}
	if recorder := runtime.Recorder; recorder != nil {
		s.exchanges = recorder.Exchanges()
		s.files = recorder.Files()
		s.recorder = recorder
	}
	return s, nil
}

func (s *service) Ready(context.Context) error {
	if s.exchanges == nil {
		return apperrors.New(apperrors.NotFound, "traffic disabled")
	}
	return nil
}

func (s *service) List(_ context.Context, q dto.TrafficQuery) dto.TrafficPage {
	out := dto.TrafficPage{Exchanges: []dto.TrafficExchange{}}
	if s.exchanges == nil {
		return out
	}
	rows, matched, _ := s.exchanges.Page(sqlite.PageQuery{Host: q.Host, Method: q.Method, Query: q.Query, Body: q.Body, Path: q.Path, Status: q.Status, RespMin: q.RespMin, RespMax: q.RespMax, Sort: q.Sort, Order: q.Order}, q.Page, q.Size)
	count, _ := s.exchanges.Count()
	state := s.proxy.State()
	out.Available = true
	out.Enabled = state.Enabled
	out.Proxy = state.Proxy
	out.Count = count
	out.Total = matched
	out.Page = q.Page
	out.Size = q.Size
	for _, row := range rows {
		out.Exchanges = append(out.Exchanges, dto.TrafficExchange{ID: row.ID, TS: time.Unix(row.TS, 0).Format(time.RFC3339), Host: row.Host, Method: row.Method, URL: row.URL, Status: row.Status, ContentType: row.ContentType, RespLen: row.RespLen})
	}
	return out
}

func (s *service) Hosts(context.Context) ([]dto.TrafficHost, error) {
	if s.exchanges == nil {
		return []dto.TrafficHost{}, nil
	}
	rows, err := s.exchanges.Hosts()
	if err != nil {
		return nil, err
	}
	var out []dto.TrafficHost
	if rows != nil {
		out = make([]dto.TrafficHost, 0, len(rows))
	}
	for _, row := range rows {
		out = append(out, dto.TrafficHost(row))
	}
	return out, nil
}

func (s *service) DeleteHost(ctx context.Context, host string) (int64, error) {
	if err := s.Ready(ctx); err != nil {
		return 0, err
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return 0, apperrors.New(apperrors.Invalid, "missing host")
	}
	return s.recorder.DeleteHost(host)
}

func (s *service) DeleteHosts(ctx context.Context, hosts []string) (int64, error) {
	if err := s.Ready(ctx); err != nil {
		return 0, err
	}
	cleaned := make([]string, 0, len(hosts))
	for _, host := range hosts {
		if host = strings.TrimSpace(host); host != "" {
			cleaned = append(cleaned, host)
		}
	}
	if len(cleaned) == 0 {
		return 0, apperrors.New(apperrors.Invalid, "missing hosts")
	}
	return s.recorder.DeleteHostsExact(cleaned)
}

func (s *service) DeleteAll(ctx context.Context) (dto.TrafficPurge, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.TrafficPurge{}, err
	}
	n, reclaimed, err := s.recorder.DeleteAll()
	return dto.TrafficPurge{Deleted: n, Reclaimed: reclaimed}, err
}

func (s *service) OpenBlob(ctx context.Context, hash string) (dto.TrafficBlob, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.TrafficBlob{}, err
	}
	hash = strings.TrimSpace(hash)
	if hash == "" {
		return dto.TrafficBlob{}, apperrors.New(apperrors.Invalid, "missing hash")
	}
	file, size, err := s.files.OpenBlob(hash)
	if err != nil {
		return dto.TrafficBlob{}, apperrors.New(apperrors.NotFound, err.Error())
	}
	return dto.TrafficBlob{ID: s.downloads.Open(ctx, file), Hash: hash, Size: size}, nil
}

func (s *service) ReadBlob(ctx context.Context, id uint64) ([]byte, error) {
	return s.downloads.Read(ctx, id)
}

func (s *service) CloseBlob(id uint64) { s.downloads.Close(id) }

func (s *service) Search(ctx context.Context, q dto.TrafficSearch) ([]dto.TrafficMatch, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	return s.recorder.Search(ctx, q)
}

func (s *service) BlobRange(ctx context.Context, hash string, offset, length int64) (dto.TrafficChunk, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.TrafficChunk{}, err
	}
	return s.recorder.BlobRange(ctx, hash, offset, length)
}

func (s *service) Exchange(ctx context.Context, id string) (dto.TrafficDetail, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.TrafficDetail{}, err
	}
	return s.recorder.Exchange(ctx, id)
}
