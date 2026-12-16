package traffic

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/Autumn-27/artex/builder/store/database/sqlite"
	trafficfile "github.com/Autumn-27/artex/builder/store/file/traffic"
	"github.com/Autumn-27/artex/builder/trafficproxy"
	"github.com/Autumn-27/artex/common/dto"
)

// Queries exposes captured data without recorder maintenance operations.
type Queries interface {
	Search(context.Context, dto.TrafficSearch) ([]dto.TrafficMatch, error)
	Exchange(context.Context, string) (dto.TrafficDetail, error)
	BlobRange(context.Context, string, int64, int64) (dto.TrafficChunk, error)
}

// Recorder is borrowed by components. Only Register owns its lifetime.
type Recorder interface {
	Queries
	Exchanges() sqlite.ExchangeReader
	Files() trafficfile.Reader
	ReadEvidence(context.Context, []string, func(EvidenceExchange) error) error

	DeleteHost(string) (int64, error)
	DeleteHostsExact([]string) (int64, error)
	DeleteAll() (int64, int64, error)
	StageDeleteHostsExact([]string) (DeleteStage, error)

	ExportHosts([]string, string) (int64, error)
	ImportArchive(string) (int64, error)
	StageDeleteHostsExactForArchive([]string, int64, int64) (DeleteStage, error)
}

// EvidenceReader gives finding preparation read-only access to captured exchanges.
type EvidenceReader interface {
	ReadEvidence(context.Context, []string, func(EvidenceExchange) error) error
}

// Every successful stage holds the recorder lock until Commit or Rollback.
type DeleteStage interface {
	Deleted() int64
	Commit() error
	Rollback() error
}

type recorder struct {
	db        sqlite.IndexMaintenance
	exchanges sqlite.ExchangeStore
	bodies    sqlite.ExchangeBodyStore
	refs      sqlite.BlobRefStore
	files     trafficfile.Store
	wmu       sync.Mutex // serializes record() vs DeleteHost (incl. blob GC)
	seq       atomic.Int64
	// reaping tracks background reclamation of legacy trees and index space, so
	// shutdown and tests can wait for it instead of racing it.
	reaping sync.WaitGroup
	// reclaiming keeps a single background reclamation in flight. Concurrent ones
	// would only contend for wmu, never finish sooner.
	reclaiming atomic.Bool
	// closed is shut by close so a reclamation abandons its remaining budget
	// instead of holding shutdown open for minutes. Nil on the zero value, which
	// stopping() treats as "not closing".
	closed    chan struct{}
	closeOnce sync.Once
}

// The process owns the shared SQLite index, including after a failed open.
func openRecorder(dir, addr string) (*recorder, trafficproxy.Proxy, error) {
	index := sqlite.GetDB()
	if index == nil {
		return nil, nil, errors.New("SQLite index is not initialized")
	}
	files := trafficfile.New(dir)
	if err := files.Prepare(); err != nil {
		return nil, nil, err
	}
	t := &recorder{
		db:        index,
		exchanges: sqlite.NewExchangeStore(index),
		bodies:    sqlite.NewExchangeBodyStore(index),
		refs:      sqlite.NewBlobRefStore(index),
		files:     files,
		closed:    make(chan struct{}),
	}
	listener, err := trafficproxy.New(dir, addr, t.record)
	if err != nil {
		return nil, nil, err
	}
	return t, listener, nil
}

func (t *recorder) Exchanges() sqlite.ExchangeReader { return t.exchanges }
func (t *recorder) Files() trafficfile.Reader        { return t.files }

// Stop background maintenance before the application releases the shared index.
func (t *recorder) close() {
	if t.closed != nil {
		t.closeOnce.Do(func() { close(t.closed) })
	}
	t.reaping.Wait()
}

// stopping reports whether close has been called. A nil channel (the zero value)
// is never ready, so this reads as "not closing" without a separate guard.
func (t *recorder) stopping() bool {
	select {
	case <-t.closed:
		return true
	default:
		return false
	}
}
