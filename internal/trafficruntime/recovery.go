package trafficruntime

import (
	"errors"
	"fmt"
	"log"
	"path/filepath"

	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
	"github.com/Autumn-27/artex/traffic"
)

// Register owns the recorder until release. The listener must be stopped by
// the caller before the recorder is closed and the binding is removed.
func Register(cfg *config.Config, dir, address string, tasks db.TaskStore) (AgentProxy, func(), error) {
	proxy, err := openProxy(dir, address, tasks)
	if err != nil {
		return AgentProxy{}, nil, err
	}
	unbind, err := Bind(cfg, proxy)
	closeRecorder := func() {
		if proxy.Recorder != nil {
			_ = proxy.Recorder.Close()
		}
	}
	if err != nil {
		closeRecorder()
		return AgentProxy{}, nil, err
	}
	return proxy, func() {
		closeRecorder()
		unbind()
	}, nil
}

// openProxy keeps recording optional. Once storage opens, recovery must succeed
// before the recorder can be published or its listener started.
func openProxy(dir, address string, tasks db.TaskStore) (AgentProxy, error) {
	proxy := AgentProxy{Settings: &settingsruntime.State{}}
	if address == "" {
		return proxy, nil
	}
	recorder, err := traffic.OpenShared(filepath.Join(dir, "traffic"), address)
	if err != nil {
		log.Printf("[traffic] disabled: %v", err)
		return proxy, nil
	}
	if err := recorder.RecoverHostDeleteStages(func(_ int64, taskID int64) (bool, error) {
		return deletionCommitted(tasks, taskID)
	}); err != nil {
		_ = recorder.Close()
		return AgentProxy{}, fmt.Errorf("recover traffic delete staging: %w", err)
	}
	proxy.Recorder = recorder
	return proxy, nil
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
