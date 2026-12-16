// Package tasks manages task creation, execution control, deletion and queries.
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
	"github.com/Autumn-27/artex/component/chatmentions"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	trafficruntime "github.com/Autumn-27/artex/internal/runtime/traffic"
)

const maxTaskNameRunes = 200

type service struct {
	tasks       db.TaskStore
	dataDir     string
	recorder    func() (trafficruntime.Recorder, error)
	profiles    db.LLMStore
	archives    db.TaskArchiveStore
	assets      db.AssetStore
	companies   db.CompanyStore
	scopes      db.TaskScopeStore
	nodes       db.ExplorationNodeStore
	edges       db.ExplorationEdgeStore
	anchors     db.ExplorationAnchorStore
	constraints db.TaskConstraintStore
	categories  db.TaskCategoryStore
	agents      db.AgentStore
	providers   llmruntime.ModelRuntime
	mentions    component.ChatMentions
	registry    taskruntime.Registry
	engine      taskruntime.Engine
	scheduler   taskruntime.Scheduler
	side        sideruntime.Runtime
}

func New(cfg *config.Config) (component.Tasks, error) {
	registry, scheduler, err := taskruntime.LookupExecution(cfg)
	if err != nil {
		return nil, err
	}
	mentions, err := chatmentions.New(cfg)
	if err != nil {
		return nil, err
	}
	providers, err := llmruntime.Lookup(cfg)
	if err != nil {
		return nil, err
	}

	side, err := sideruntime.Lookup(cfg)
	if err != nil {
		return nil, err
	}
	return &service{
		side:    side,
		tasks:   db.NewTaskStore(),
		dataDir: cfg.DataDir,
		recorder: func() (trafficruntime.Recorder, error) {
			runtime, err := trafficruntime.Lookup(cfg)
			return runtime.Recorder, err
		},
		profiles:    db.NewLLMStore(),
		archives:    db.NewTaskArchiveStore(),
		assets:      db.NewAssetStore(),
		companies:   db.NewCompanyStore(),
		scopes:      db.NewTaskScopeStore(),
		nodes:       db.NewExplorationNodeStore(),
		edges:       db.NewExplorationEdgeStore(),
		anchors:     db.NewExplorationAnchorStore(),
		constraints: db.NewTaskConstraintStore(),
		categories:  db.NewTaskCategoryStore(),
		agents:      db.NewAgentStore(),
		providers:   providers,
		mentions:    mentions,
		registry:    registry,
		engine:      scheduler.Engine(),
		scheduler:   scheduler,
	}, nil
}

func (s *service) List(ctx context.Context) (dto.TaskList, error) {
	active := s.registry.ActiveID()
	list := s.registry.List()
	metrics, _ := s.tasks.TaskListMetricsAll()
	blockers, _ := s.archives.TaskArchiveBlockers()
	out := dto.TaskList{Tasks: make([]dto.Task, 0, len(list)), Active: active}
	for _, snapshot := range list {
		task := fromSnapshot(snapshot)
		applyArchiveBlocker(&task, blockers)
		metric := metrics[task.ExplorationID]
		task.Tokens = dto.ExplorationTokenTotal{InputTokens: metric.Tokens.InputTokens, OutputTokens: metric.Tokens.OutputTokens, CacheReadTokens: metric.Tokens.CacheReadTokens, CacheWriteTokens: metric.Tokens.CacheWriteTokens}
		task.LastActivity = metric.LastActivity
		if live := s.registry.LastActivity(task.ID); live > task.LastActivity {
			task.LastActivity = live
		}
		task.GoalsTotal, task.GoalsMet, task.InFlight = metric.Goals.Total, metric.Goals.Met, metric.RunningIntents
		task.Findings = dto.TaskFindingSeverity{Critical: metric.Findings.Critical, High: metric.Findings.High, Medium: metric.Findings.Medium, Low: metric.Findings.Low}
		out.Tasks = append(out.Tasks, task)
	}
	return out, nil
}

func (s *service) CheckExists(ctx context.Context, id string) error {
	if !s.registry.Exists(id) {
		return apperrors.New(apperrors.NotFound, "task not found")
	}
	return nil
}

// Resolve the exact task at access time. Writes recheck membership after
// admission and request decoding.
func (s *service) nodeExplorationID(id string) (int64, error) {
	expID, ok := s.registry.ExplorationID(id)
	if !ok {
		return 0, apperrors.New(apperrors.NotFound, "task not found")
	}
	return expID, s.requireNodes()
}

func (s *service) requireNodes() error {
	if s.nodes == nil {
		return apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	return nil
}

// Writes return the live snapshot without the archive lookup used by GET.
func (s *service) snapshot(id string) (*dto.Task, error) {
	task := s.registry.Get(id)
	if task == nil {
		return nil, apperrors.New(apperrors.NotFound, "task not found")
	}
	out := fromSnapshot(*task)
	return &out, nil
}

func (s *service) Get(ctx context.Context, id string) (*dto.Task, error) {
	task, err := s.snapshot(id)
	if err != nil {
		return nil, err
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
	numeric, err := strconv.ParseInt(id, 10, 64)
	if err != nil || numeric <= 0 {
		return nil, apperrors.New(apperrors.NotFound, "task not found")
	}
	published, err := s.registry.CommitMetadata(id, func() (*dto.TaskMetadata, error) {
		row, err := s.tasks.UpdateTask(numeric, db.TaskPatch{Name: patch.Name, Pinned: patch.Pinned})
		if err != nil || row == nil {
			return nil, err
		}
		return &dto.TaskMetadata{Name: row.Name, PinnedAt: dto.TaskUnixSeconds(row.PinnedAt)}, nil
	})
	if err != nil {
		return nil, err
	}
	if !published {
		return nil, apperrors.New(apperrors.NotFound, "task not found")
	}
	return s.snapshot(id)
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
