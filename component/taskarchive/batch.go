package taskarchive

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/taskid"
)

func (s *management) QueueBatch(ctx context.Context, raw []string) (dto.TaskArchiveBatch, error) {
	parsed := taskid.NormalizeBatch(raw)
	if len(parsed) == 0 {
		return dto.TaskArchiveBatch{}, apperrors.New(apperrors.Invalid, "task_ids 不能为空")
	}
	if len(parsed) > 100 {
		return dto.TaskArchiveBatch{}, apperrors.New(apperrors.Invalid, "一次最多处理 100 个任务")
	}
	ids := make([]string, 0, len(parsed))
	items := make([]dto.TaskArchiveBatchItem, 0, len(parsed))
	for _, item := range parsed {
		if !item.Valid {
			items = append(items, dto.TaskArchiveBatchItem{ID: item.ID, Error: "任务 id 无效"})
			continue
		}
		ids = append(ids, item.ID)
	}
	ids = s.orderLiveTaskArchiveBatch(ids)
	for _, id := range ids {
		numeric, _ := strconv.ParseInt(id, 10, 64)
		archive, err := s.store.QueueTaskArchive(numeric)
		item := dto.TaskArchiveBatchItem{ID: id, OK: err == nil, Queued: err == nil}
		if err != nil {
			item.Error = err.Error()
		} else {
			item.Archive = archive.ID
		}
		items = append(items, item)
	}
	s.runtime.NotifyWorker()
	return dto.TaskArchiveBatch{Items: items}, nil
}

func (s *management) RestoreBatch(ctx context.Context, ids []int64) (dto.TaskArchiveBatch, error) {
	return s.actionBatch(ids, true)
}
func (s *management) DeleteBatch(ctx context.Context, ids []int64) (dto.TaskArchiveBatch, error) {
	return s.actionBatch(ids, false)
}
func (s *management) actionBatch(raw []int64, restore bool) (dto.TaskArchiveBatch, error) {
	ids, err := normalizeArchiveIDs(raw)
	if err != nil {
		return dto.TaskArchiveBatch{}, apperrors.New(apperrors.Invalid, err.Error())
	}
	ids = s.orderColdTaskArchiveBatch(ids, restore)
	items := make([]dto.TaskArchiveBatchItem, 0, len(ids))
	for _, id := range ids {
		var archive *db.TaskArchive
		if restore {
			archive, err = s.store.QueueTaskArchiveRestore(id)
		} else {
			archive, err = s.store.QueueTaskArchiveDelete(id)
		}
		item := dto.TaskArchiveBatchItem{ID: strconv.FormatInt(id, 10), Archive: id, OK: err == nil, Queued: err == nil}
		if err != nil {
			item.Error = err.Error()
		} else if archive != nil {
			item.Archive = archive.ID
		}
		items = append(items, item)
	}
	s.runtime.NotifyWorker()
	return dto.TaskArchiveBatch{Items: items}, nil
}

func normalizeArchiveIDs(ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, errors.New("archive_ids 不能为空")
	}
	if len(ids) > 100 {
		return nil, errors.New("一次最多处理 100 个归档")
	}
	seen := map[int64]bool{}
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, fmt.Errorf("归档 id %d 无效", id)
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}

func (s *management) orderLiveTaskArchiveBatch(ids []string) []string {
	sources := map[string][]string{}
	for _, id := range ids {
		for _, sourceID := range s.registry.TaskSources(id) {
			sources[id] = append(sources[id], strconv.FormatInt(sourceID, 10))
		}
	}
	return topoTaskIDs(ids, sources, false)
}

func (s *management) orderColdTaskArchiveBatch(ids []int64, restore bool) []int64 {
	taskToArchive := map[string]int64{}
	sources := map[string][]string{}
	var taskIDs []string
	for _, id := range ids {
		archive, err := s.store.GetTaskArchive(id)
		if err != nil || archive == nil {
			continue
		}
		taskID := strconv.FormatInt(archive.TaskID, 10)
		taskToArchive[taskID] = id
		taskIDs = append(taskIDs, taskID)
		for _, sourceID := range archive.SourceTaskIDs {
			sources[taskID] = append(sources[taskID], strconv.FormatInt(sourceID, 10))
		}
	}
	orderedTasks := topoTaskIDs(taskIDs, sources, restore)
	ordered := make([]int64, 0, len(ids))
	seen := map[int64]bool{}
	for _, taskID := range orderedTasks {
		id := taskToArchive[taskID]
		ordered = append(ordered, id)
		seen[id] = true
	}
	for _, id := range ids {
		if !seen[id] {
			ordered = append(ordered, id)
		}
	}
	return ordered
}

// topoTaskIDs orders source->dependent for restore and dependent->source for
// archive/delete. Cycles are impossible at creation, but stable fallback keeps a
// damaged database operable.
func topoTaskIDs(ids []string, sources map[string][]string, restore bool) []string {
	set := map[string]bool{}
	for _, id := range ids {
		set[id] = true
	}
	adjacency := map[string][]string{}
	indegree := map[string]int{}
	for id := range set {
		indegree[id] = 0
	}
	for dependent, sourceIDs := range sources {
		for _, source := range sourceIDs {
			if !set[dependent] || !set[source] {
				continue
			}
			from, to := dependent, source
			if restore {
				from, to = source, dependent
			}
			adjacency[from] = append(adjacency[from], to)
			indegree[to]++
		}
	}
	queue := []string{}
	for _, id := range ids {
		if indegree[id] == 0 {
			queue = append(queue, id)
		}
	}
	ordered := make([]string, 0, len(ids))
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		ordered = append(ordered, id)
		for _, next := range adjacency[id] {
			indegree[next]--
			if indegree[next] == 0 {
				queue = append(queue, next)
			}
		}
	}
	if len(ordered) != len(ids) {
		seen := map[string]bool{}
		for _, id := range ordered {
			seen[id] = true
		}
		for _, id := range ids {
			if !seen[id] {
				ordered = append(ordered, id)
			}
		}
	}
	return ordered
}
