package traffic

import (
	"context"
	"errors"
	"fmt"
	"log"

	trafficfile "github.com/Autumn-27/artex/builder/store/file/traffic"
)

// DeleteHost removes every recorded exchange whose host contains the given
// substring — mirroring the UI's host filter, so what you filtered is what gets
// deleted. Everything lives in SQLite, so the deletion is one transaction across
// the index, bodies, full-text index and blob references. Content-addressed
// blobs are shared across hosts and so are garbage-collected afterwards rather
// than deleted by host. Returns rows deleted.
func (t *recorder) DeleteHost(host string) (int64, error) {
	t.wmu.Lock()
	defer t.wmu.Unlock()
	// Resolved before the rows go away: with a substring match, the index is the
	// only record of which host directories the filter actually hit.
	hosts, err := t.exchanges.MatchingHosts(host)
	if err != nil {
		return 0, err
	}
	tx, err := t.exchanges.StageDeleteHost(host)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	n := tx.Deleted()
	// Staged before the commit so a filesystem failure can still abort the whole
	// deletion, and before gcBlobs so reference collection sees the correct live
	// set — a staged tree is invisible to it.
	stage, err := t.files.StageHosts(hosts, nil)
	if err != nil {
		return 0, errors.Join(err, rollbackFiles(stage))
	}
	if err := tx.Commit(); err != nil {
		return 0, errors.Join(fmt.Errorf("提交流量索引删除: %w", err), rollbackFiles(stage))
	}
	t.reapStage(stage)
	if n > 0 {
		t.reclaim()
		if err := t.gcBlobs(); err != nil {
			return n, err
		}
	}
	return n, nil
}

// DeleteAll removes every recorded exchange — the page's clear-everything
// action. It differs from the host-scoped deletions in two ways. It sweeps host
// directories without consulting the index, because "clear everything" should
// leave nothing behind and a directory whose rows are already gone would
// otherwise survive. And it ends with a full compaction: VACUUM costs what it
// keeps, so an emptied index is the one moment it is free, and it is also the
// only way to switch on auto_vacuum for a database created without it.
//
// Evidence already bound to a finding is untouched. Those bodies were copied
// into the evidence store when they were bound, precisely so that disposable
// traffic could be cleared without taking proof with it.
//
// Returns the number of exchanges deleted and how many bytes of index the
// compaction handed back.
func (t *recorder) DeleteAll() (deleted int64, reclaimed int64, err error) {
	t.wmu.Lock()
	defer t.wmu.Unlock()
	before := t.files.IndexBytes()
	trees, err := t.files.AllHostTrees()
	if err != nil {
		return 0, 0, err
	}
	tx, err := t.exchanges.StageDeleteAll()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	deleted = tx.Deleted()
	// Staged before the commit so a filesystem failure can still abort the whole
	// deletion, exactly as in DeleteHost.
	stage, err := t.files.StageAll(trees)
	if err != nil {
		return 0, 0, errors.Join(err, rollbackFiles(stage))
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, errors.Join(fmt.Errorf("提交流量索引删除: %w", err), rollbackFiles(stage))
	}
	t.reapStage(stage)
	if err := t.gcBlobs(); err != nil {
		return deleted, 0, err
	}
	if err := t.db.CompactIndex(context.Background()); err != nil {
		// The deletion is already durable; compaction is disk space, not
		// correctness, so it must not turn a completed purge into a failed one.
		log.Printf("[traffic] 压实索引失败：%v", err)
		return deleted, 0, nil
	}
	return deleted, before - t.files.IndexBytes(), nil
}

func rollbackFiles(stage trafficfile.DeleteStage) error {
	if stage == nil {
		return nil
	}
	return stage.Rollback()
}

// DeleteHostsExact removes recorded exchanges for a set of EXACT hosts (the
// batch path for the page's multi-select delete): index rows + each host's file
// tree, then one blob-GC pass. Exact match — unlike DeleteHost's substring —
// so picking "api.example.com" never sweeps "api.example.com.cn". Returns rows
// deleted. Duplicate hosts are harmless (idempotent deletes, single tree pass).
func (t *recorder) DeleteHostsExact(hosts []string) (int64, error) {
	stage, err := t.StageDeleteHostsExact(hosts)
	if err != nil {
		return 0, err
	}
	deleted := stage.Deleted()
	if err := stage.Commit(); err != nil {
		return deleted, err
	}
	return deleted, nil
}
