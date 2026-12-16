package task

import (
	"fmt"
	"log"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
)

// PrepareCreation normalizes the fields shared by HTTP and tool requests.
// Each entry point validates its own profile options in protocol order.
func PrepareCreation(registry Registry, in dto.TaskCreate) (dto.TaskCreation, error) {
	if strings.TrimSpace(in.Description) == "" {
		in.Description = "未命名任务"
	}
	if in.TimeoutSeconds < 0 {
		in.TimeoutSeconds = 0
	}
	if len(in.SourceTaskIDs) > db.MaxTaskSourceCount {
		return dto.TaskCreation{}, apperrors.New(apperrors.Invalid, fmt.Sprintf("关联任务最多选择 %d 个", db.MaxTaskSourceCount))
	}
	var sourceIDs []int64
	seenSources := map[int64]bool{}
	for _, raw := range in.SourceTaskIDs {
		id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil || id <= 0 || seenSources[id] {
			return dto.TaskCreation{}, apperrors.New(apperrors.Invalid, "关联任务 id 无效或重复")
		}
		if !registry.Exists(strconv.FormatInt(id, 10)) {
			return dto.TaskCreation{}, apperrors.New(apperrors.Invalid, fmt.Sprintf("关联任务 #%d 不存在", id))
		}
		seenSources[id] = true
		sourceIDs = append(sourceIDs, id)
	}
	return dto.TaskCreation{
		Description: in.Description, Goal: in.Goal,
		SeedFirstIntent: in.SeedFirstIntent != nil && *in.SeedFirstIntent,
		Options: dto.TaskCreateOptions{
			SourceTaskIDs: sourceIDs, TimeoutSeconds: in.TimeoutSeconds,
			PlanHeartbeatSeconds: in.PlanHeartbeatSeconds,
		},
	}, nil
}

// Publication is the commit point. Later failures must not prompt a retry
// that would create a second task.
func (r *taskRegistry) CreateAndLaunch(in dto.TaskCreation) (TaskSnapshot, error) {
	created, err := r.commitCreation(in)
	if err != nil {
		return TaskSnapshot{}, err
	}
	id := created.Info().ID
	if !in.Spawned {
		log.Printf("[task] 新建任务 #%s «%s» 目标: %s", id, in.Description, in.Goal)
	} else if ref := in.ParentRef; ref != "" {
		if numeric, err := strconv.ParseInt(id, 10, 64); err == nil {
			_ = created.scheduler.Store.SetParentRef(numeric, ref)
		}
	}

	release, ok := created.BeginOperation()
	if !ok {
		return created.Snapshot(), nil
	}
	// Finish preparation before entering the scheduler, which acquires its
	// own operation slot under the concurrency lock.
	func() {
		defer release()
		r.execution.initializer.prepare(created.Info(), in.Description+" "+in.Goal, in.SeedFirstIntent)
	}()
	if _, err := created.Admit("bootstrap"); err != nil {
		log.Printf("[concurrency] task %s 启动失败: %v", id, err)
	}
	return created.Snapshot(), nil
}
