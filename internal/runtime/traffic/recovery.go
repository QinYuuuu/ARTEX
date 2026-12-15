package traffic

import (
	"errors"
	"fmt"
	"log"
	"path/filepath"

	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
)

// Register owns the recorder until release. The listener must be stopped by
// the caller before the recorder is closed and the binding is removed.
func Register(cfg *config.Config, dir, address string, tasks db.TaskStore) (AgentProxy, func(), error) {
	proxy := AgentProxy{Settings: &settingsruntime.State{}}
	closeRecorder := func() {}
	// Opening the optional listener may fail. Once the store opens, pending
	// stages must resolve before either the binding or the listener is published.
	if address != "" {
		r, listener, err := openRecorder(filepath.Join(dir, "traffic"), address)
		if err != nil {
			log.Printf("[traffic] disabled: %v", err)
		} else {
			if err := r.recoverHostDeleteStages(func(_ int64, taskID int64) (bool, error) {
				return deletionCommitted(tasks, taskID)
			}); err != nil {
				r.close()
				return AgentProxy{}, nil, fmt.Errorf("recover traffic delete staging: %w", err)
			}
			closeRecorder = r.close
			proxy.Recorder, proxy.Listener = r, listener
		}
	}
	unbind, err := Bind(cfg, proxy)
	if err != nil {
		closeRecorder()
		return AgentProxy{}, nil, err
	}
	return proxy, func() {
		closeRecorder()
		unbind()
	}, nil
}

// GetTask hides archived and permanently deleted tasks. Visible tasks,
// including restored ones, need their staged traffic put back.
func deletionCommitted(tasks db.TaskStore, taskID int64) (bool, error) {
	if taskID <= 0 {
		return false, errors.New("归档流量暂存日志缺少任务 ID")
	}
	if tasks == nil {
		return false, nil
	}
	task, err := tasks.GetTask(taskID)
	return err == nil && task == nil, err
}

// recoverHostDeleteStages resolves filesystem moves left by a process exit.
// SQLite rolls open transactions back on restart, while the supplied callback
// identifies task archives whose PostgreSQL compaction already committed.
func (t *recorder) recoverHostDeleteStages(archiveCommitted func(int64, int64) (bool, error)) error {
	if t == nil {
		return nil
	}
	t.wmu.Lock()
	defer t.wmu.Unlock()
	pending, scanErr := t.files.PendingStages()
	var errs []error
	if scanErr != nil {
		errs = append(errs, scanErr)
	}
	needsGC := false
	for _, journal := range pending {
		var err error
		committed := false
		if journal.ArchiveID > 0 {
			if archiveCommitted == nil {
				errs = append(errs, fmt.Errorf("流量归档 %d 无状态解析器", journal.ArchiveID))
				continue
			}
			committed, err = archiveCommitted(journal.ArchiveID, journal.TaskID)
			if err != nil {
				errs = append(errs, err)
				continue
			}
		} else if len(journal.Hosts) > 0 {
			committed, err = t.exchanges.HostsEmpty(journal.Hosts)
			if err != nil {
				errs = append(errs, err)
				continue
			}
		}
		if !committed {
			if err := journal.Stage.Rollback(); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		if err := t.deleteArchivedHosts(journal.Hosts); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := journal.Stage.Commit(); err != nil {
			errs = append(errs, err)
			continue
		}
		needsGC = true
	}
	if needsGC {
		t.reclaim()
		if err := t.gcBlobs(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (t *recorder) deleteArchivedHosts(hosts []string) error {
	stage, err := t.exchanges.StageDeleteExact(hosts)
	if err != nil {
		return err
	}
	return stage.Commit()
}
