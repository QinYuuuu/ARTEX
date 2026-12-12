// Package tasks implements task queries and display metadata validation.
package tasks

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacy "github.com/Autumn-27/artex/internal/compat/tasks"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

const maxTaskNameRunes = 200

type service struct {
	tasks           db.TaskStore
	archives        db.TaskArchiveStore
	runtime         legacy.Runtime
	assets          db.AssetStore
	explorations    func(int64) db.ExplorationStore
	categories      db.TaskCategoryStore
	categoryRuntime categoryAssignmentRuntime
}

func New(cfg *config.Config) (component.Tasks, error) {
	runtime, err := legacy.Get(cfg)
	if err != nil {
		return nil, err
	}
	registry, err := taskruntime.Lookup(cfg)
	if err != nil {
		return nil, err
	}
	return &service{
		tasks:           db.NewTaskStore(),
		archives:        db.NewTaskArchiveStore(),
		runtime:         runtime,
		assets:          db.NewAssetStore(),
		explorations:    db.NewExplorationStore,
		categories:      db.NewTaskCategoryStore(),
		categoryRuntime: registry,
	}, nil
}

func (s *service) List(ctx context.Context) (dto.TaskList, error) {
	active := s.runtime.ActiveID()
	list := s.runtime.List()
	metrics, _ := s.tasks.TaskListMetricsAll()
	blockers, _ := s.archives.TaskArchiveBlockers()
	out := dto.TaskList{Tasks: make([]dto.Task, 0, len(list)), Active: active}
	for _, task := range list {
		applyArchiveBlocker(&task, blockers)
		metric := metrics[task.ExplorationID]
		task.Tokens = dto.ExplorationTokenTotal{InputTokens: metric.Tokens.InputTokens, OutputTokens: metric.Tokens.OutputTokens, CacheReadTokens: metric.Tokens.CacheReadTokens, CacheWriteTokens: metric.Tokens.CacheWriteTokens}
		task.LastActivity = metric.LastActivity
		if live := s.runtime.LastActivity(task.ID); live > task.LastActivity {
			task.LastActivity = live
		}
		task.GoalsTotal, task.GoalsMet, task.InFlight = metric.Goals.Total, metric.Goals.Met, metric.RunningIntents
		task.Findings = dto.TaskFindingSeverity{Critical: metric.Findings.Critical, High: metric.Findings.High, Medium: metric.Findings.Medium, Low: metric.Findings.Low}
		out.Tasks = append(out.Tasks, task)
	}
	return out, nil
}

func (s *service) CheckExists(ctx context.Context, id string) error {
	if s.runtime.Get(id) == nil {
		return apperrors.New(apperrors.NotFound, "task not found")
	}
	return nil
}

func (s *service) Get(ctx context.Context, id string) (*dto.Task, error) {
	task := s.runtime.Get(id)
	if task == nil {
		return nil, apperrors.New(apperrors.NotFound, "task not found")
	}
	blockers, _ := s.archives.TaskArchiveBlockers()
	applyArchiveBlocker(task, blockers)
	return task, nil
}

func (s *service) UpdateMetadata(ctx context.Context, id string, patch dto.TaskMetadataPatch) (*dto.Task, error) {
	if err := s.CheckExists(ctx, id); err != nil {
		return nil, err
	}
	if patch.Name == nil && patch.Pinned == nil {
		return nil, apperrors.New(apperrors.Invalid, "至少需要提供 name 或 pinned")
	}
	if patch.Name != nil {
		name := strings.TrimSpace(*patch.Name)
		if name == "" {
			return nil, apperrors.New(apperrors.Invalid, "任务名称不能为空")
		}
		if utf8.RuneCountInString(name) > maxTaskNameRunes {
			return nil, apperrors.New(apperrors.Invalid, fmt.Sprintf("任务名称最多 %d 个字符", maxTaskNameRunes))
		}
		patch.Name = &name
	}
	// The legacy owner holds the metadata lock across persistence and publication.
	task, err := s.runtime.UpdateMetadata(id, patch)
	if err != nil {
		return nil, err
	}
	if task == nil {
		return nil, apperrors.New(apperrors.NotFound, "task not found")
	}
	return task, nil
}

func applyArchiveBlocker(task *dto.Task, blockers map[int64]int64) {
	if task == nil || len(blockers) == 0 {
		return
	}
	id, err := strconv.ParseInt(task.ID, 10, 64)
	if err != nil {
		return
	}
	if dependent := blockers[id]; dependent > 0 {
		task.ArchiveBlockedBy = strconv.FormatInt(dependent, 10)
	}
}
