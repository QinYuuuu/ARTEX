package traffic

import (
	"errors"
	"fmt"

	"github.com/Autumn-27/artex/builder/store/database/sqlite"
	trafficfile "github.com/Autumn-27/artex/builder/store/file/traffic"
)

// hostDeleteStage keeps the SQLite delete transaction open so a task deletion
// can be coordinated with PostgreSQL: the traffic side is staged here and only
// committed once the caller's own transaction has succeeded. The recorder write
// lock is held until Commit or Rollback, so no recorder can add rows or a blob
// reference for a host that is mid-deletion. Rollback also restores any legacy
// host directories moved into staging.
type hostDeleteStage struct {
	traffic *recorder
	tx      sqlite.DeleteStage
	files   trafficfile.DeleteStage
	deleted int64
	done    bool
}

// Deleted reports the number of exchange rows selected by this stage.
func (s *hostDeleteStage) Deleted() int64 {
	if s == nil {
		return 0
	}
	return s.deleted
}

// StageDeleteHostsExact prepares a reversible exact-host deletion. Callers must
// finish every successful stage with Commit or Rollback.
func (t *recorder) StageDeleteHostsExact(hosts []string) (DeleteStage, error) {
	return t.stageDeleteHostsExact(hosts, 0, 0)
}

// StageDeleteHostsExactForArchive ties the reversible traffic deletion to a
// persistent task archive. Startup recovery uses archiveCommitted to decide
// whether an interrupted stage must be completed or rolled back.
func (t *recorder) StageDeleteHostsExactForArchive(hosts []string, archiveID, taskID int64) (DeleteStage, error) {
	if archiveID <= 0 || taskID <= 0 {
		return nil, errors.New("archive and task ids must be positive")
	}
	return t.stageDeleteHostsExact(hosts, archiveID, taskID)
}

func (t *recorder) stageDeleteHostsExact(hosts []string, archiveID, taskID int64) (DeleteStage, error) {
	t.wmu.Lock()
	stage := &hostDeleteStage{traffic: t}
	fail := func(cause error) (DeleteStage, error) {
		if rollbackErr := stage.rollbackLocked(); rollbackErr != nil {
			return nil, errors.Join(cause, fmt.Errorf("回滚流量删除: %w", rollbackErr))
		}
		return nil, cause
	}
	abort := func(cause error) (DeleteStage, error) {
		t.wmu.Unlock()
		stage.done = true
		return nil, cause
	}

	unique := make([]string, 0, len(hosts))
	seen := make(map[string]struct{}, len(hosts))
	for _, host := range hosts {
		if _, ok := seen[host]; ok {
			continue
		}
		seen[host] = struct{}{}
		unique = append(unique, host)
	}

	tx, err := t.exchanges.StageDeleteExact(unique)
	if err != nil {
		return abort(err)
	}
	stage.tx = tx
	stage.deleted = tx.Deleted()
	stage.files, err = t.files.StageHosts(unique, &trafficfile.Recovery{
		Hosts: uniqueArchiveHosts(unique), ArchiveID: archiveID, TaskID: taskID,
	})
	if err != nil {
		return fail(err)
	}
	return stage, nil
}

// Rollback discards the staged deletion, leaving the traffic store untouched.
func (s *hostDeleteStage) Rollback() error {
	if s == nil || s.done {
		return nil
	}
	return s.rollbackLocked()
}

func (s *hostDeleteStage) rollbackLocked() error {
	if s == nil || s.done {
		return nil
	}
	var errs []error
	if s.tx != nil {
		if err := s.tx.Rollback(); err != nil {
			errs = append(errs, fmt.Errorf("回滚流量索引: %w", err))
		}
	}
	if err := rollbackFiles(s.files); err != nil {
		errs = append(errs, err)
	}
	s.done = true
	s.traffic.wmu.Unlock()
	return errors.Join(errs...)
}

// Commit makes the staged deletion permanent. SQLite is committed only after
// the caller has committed its PostgreSQL task deletion.
func (s *hostDeleteStage) Commit() error {
	if s == nil || s.done {
		return nil
	}
	if err := s.tx.Commit(); err != nil {
		// A failed SQLite commit normally rolls the transaction back. Restore the
		// trees so the traffic store remains internally consistent and recoverable.
		restoreErr := rollbackFiles(s.files)
		s.done = true
		s.traffic.wmu.Unlock()
		return errors.Join(fmt.Errorf("提交流量索引删除: %w", err), restoreErr)
	}
	// Unlinking the staged trees is what used to hold the write lock for hours;
	// it now runs in the background, while collection below only needs them to be
	// out of the live tree — which the staging rename already guaranteed.
	s.traffic.reapStage(s.files)
	s.traffic.reclaim()
	var errs []error
	if err := s.traffic.gcBlobs(); err != nil {
		errs = append(errs, fmt.Errorf("回收流量 blob: %w", err))
	}
	s.done = true
	s.traffic.wmu.Unlock()
	return errors.Join(errs...)
}
