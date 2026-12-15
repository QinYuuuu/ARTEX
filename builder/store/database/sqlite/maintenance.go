package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"log"
)

const (
	autoVacuumIncremental = 2
	reclaimChunkPages     = 8192
	reclaimMergePages     = 256
	reclaimMergeSteps     = 16
)

func (d *DB) IncrementalVacuum() bool { return d.incrementalVacuum }

// Pin the empty-file check, auto_vacuum and VACUUM to one connection.
// Existing files keep their vacuum mode until an explicit full compaction.
func (d *DB) prepareIndex(ctx context.Context) error {
	conn, err := d.BunDB.DB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var tables int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table'`).Scan(&tables); err != nil {
		return err
	}
	if tables == 0 {
		for _, p := range []string{`PRAGMA auto_vacuum=incremental`, `VACUUM`} {
			if _, err := conn.ExecContext(ctx, p); err != nil {
				return err
			}
		}
	}
	var mode int
	if err := conn.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&mode); err != nil {
		return err
	}
	d.incrementalVacuum = mode == autoVacuumIncremental
	if !d.incrementalVacuum {
		log.Printf("[traffic] 索引库未启用增量回收（auto_vacuum=%d）：删除流量不会缩小 index.sqlite，需要执行一次存储压缩来转换", mode)
	}
	return nil
}

// CompactIndex converts legacy indexes only after a full purge. VACUUM and
// the mode change must use the same pinned connection.
func (d *DB) CompactIndex(ctx context.Context) error {
	conn, err := d.BunDB.DB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := newExchangeFTSStore(conn).optimize(ctx); err != nil {
		return fmt.Errorf("合并全文索引: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `PRAGMA auto_vacuum=incremental`); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `VACUUM`); err != nil {
		return fmt.Errorf("压实索引: %w", err)
	}
	var mode int
	if err := conn.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&mode); err != nil {
		return err
	}
	// A legacy database has just been converted, so later deletions can reclaim
	// space on their own instead of waiting for another purge.
	d.incrementalVacuum = mode == autoVacuumIncremental
	if _, err := conn.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return fmt.Errorf("截断 WAL: %w", err)
	}
	return nil
}

// Reclamation pins a single connection across bounded steps. The recorder
// owns the write lock, scheduling and cancellation between steps.
type Reclamation interface {
	Step(context.Context) (bool, error)
	Checkpoint(context.Context) error
	Close() error
}

type IndexMaintenance interface {
	BeginReclamation(context.Context) (Reclamation, error)
	CompactIndex(context.Context) error
}

type reclamation struct {
	db     *DB
	conn   *sql.Conn
	merges int
}

func (d *DB) BeginReclamation(ctx context.Context) (Reclamation, error) {
	conn, err := d.BunDB.DB.Conn(ctx)
	if err != nil {
		return nil, err
	}
	return &reclamation{db: d, conn: conn, merges: reclaimMergeSteps}, nil
}

func (r *reclamation) Close() error { return r.conn.Close() }

func (r *reclamation) Checkpoint(ctx context.Context) error {
	_, err := r.conn.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
	return err
}

func (r *reclamation) Step(ctx context.Context) (bool, error) {
	conn := r.conn
	progressed := false
	if r.merges > 0 {
		if err := newExchangeFTSStore(conn).merge(ctx, reclaimMergePages); err != nil {
			return false, fmt.Errorf("合并全文索引: %w", err)
		}
		r.merges--
		progressed = true
	}
	if !r.db.incrementalVacuum {
		// incremental_vacuum is a silent no-op on a database created with
		// auto_vacuum=0; only a full compaction can convert one. Merging the
		// full-text index above still pays off, so stop here rather than earlier.
		return progressed, nil
	}
	var before, after int
	if err := conn.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&before); err != nil {
		return false, err
	}
	if before == 0 {
		return progressed, nil
	}
	// The budget is a constant and PRAGMA arguments cannot be bound as parameters.
	if _, err := conn.ExecContext(ctx, fmt.Sprintf(`PRAGMA incremental_vacuum(%d)`, reclaimChunkPages)); err != nil {
		return false, fmt.Errorf("回收索引空闲页: %w", err)
	}
	if err := conn.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&after); err != nil {
		return false, err
	}
	// Progress, not an empty freelist, is the right stopping condition:
	// incremental_vacuum can only release pages it manages to move to the end of
	// the file, so a residual freelist it cannot shrink is a normal outcome.
	return progressed || after < before, nil
}
