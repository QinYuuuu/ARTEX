// Package traffic borrows the existing recorder's SQLite/file storage and locks.
package traffic

import (
	legacy "github.com/Autumn-27/artex/traffic"
	"io"
)

type PageQuery = legacy.PageQuery
type Exchange = legacy.ExchangeMeta
type Host = legacy.HostCount

// Store never opens another SQLite connection or starts a recording proxy.
type Store interface {
	Page(PageQuery, int, int) ([]Exchange, int, error)
	Count() (int, error)
	Hosts() ([]Host, error)
	DeleteHost(string) (int64, error)
	DeleteHostsExact([]string) (int64, error)
	DeleteAll() (int64, int64, error)
	Get(string) (string, string, error)
	Blob(string) (io.ReadCloser, int64, error)
}

type store struct{ source *legacy.Traffic }

var _ Store = (*store)(nil)

func New(source *legacy.Traffic) Store {
	if source == nil {
		return nil
	}
	return &store{source: source}
}

func (s *store) Page(q PageQuery, page, size int) ([]Exchange, int, error) {
	return s.source.Page(q, page, size)
}

func (s *store) Count() (int, error) { return s.source.Count() }

func (s *store) Hosts() ([]Host, error) { return s.source.Hosts() }

func (s *store) DeleteHost(host string) (int64, error) { return s.source.DeleteHost(host) }

func (s *store) DeleteHostsExact(hosts []string) (int64, error) {
	return s.source.DeleteHostsExact(hosts)
}

func (s *store) DeleteAll() (int64, int64, error) { return s.source.DeleteAll() }

func (s *store) Get(id string) (string, string, error) { return s.source.Get(id) }

func (s *store) Blob(hash string) (io.ReadCloser, int64, error) { return s.source.Blob(hash) }
