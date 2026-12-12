package taskarchive

import (
	"context"
	"errors"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacy "github.com/Autumn-27/artex/internal/compat/taskarchive"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/Autumn-27/artex/internal/taskid"
)

type management struct {
	store    db.TaskArchiveStore
	registry taskruntime.TaskRegistry
	runtime  legacy.Runtime
}

// NewManagement borrows the pool, live registry and worker notification binding.
// Repeated construction does not start or recover any jobs.
func NewManagement(cfg *config.Config) (component.TaskArchives, error) {
	runtime, err := legacy.Get(cfg)
	if err != nil {
		return nil, err
	}
	registry, err := taskruntime.Lookup(cfg)
	if err != nil {
		return nil, err
	}
	return &management{store: db.NewTaskArchiveStore(), registry: registry, runtime: runtime}, nil
}

func (s *management) List(ctx context.Context, in dto.TaskArchiveQuery) (dto.TaskArchivePage, error) {
	page, err := s.store.ListTaskArchives(in.Search, in.State, in.Page, in.Size)
	if err != nil {
		return dto.TaskArchivePage{}, err
	}
	out := dto.TaskArchivePage{Total: page.Total, Page: page.Page, Size: page.Size}
	if page.Items != nil {
		out.Items = make([]dto.TaskArchive, 0, len(page.Items))
	}
	for _, item := range page.Items {
		out.Items = append(out.Items, *archiveDTO(&item))
	}
	return out, nil
}

func (s *management) Get(ctx context.Context, id int64) (*dto.TaskArchive, error) {
	item, err := s.store.GetTaskArchive(id)
	if err != nil {
		return nil, err
	}
	if item == nil {
		return nil, apperrors.New(apperrors.NotFound, "归档不存在")
	}
	return archiveDTO(item), nil
}

func (s *management) Queue(ctx context.Context, id string) (*dto.TaskArchive, error) {
	id, ok := taskid.Canonical(id)
	if !ok {
		return nil, apperrors.New(apperrors.Invalid, "任务 id 无效")
	}
	numeric, _ := strconv.ParseInt(id, 10, 64)
	item, err := s.store.QueueTaskArchive(numeric)
	return s.queued(item, err)
}

func (s *management) Restore(ctx context.Context, id int64) (*dto.TaskArchive, error) {
	item, err := s.store.QueueTaskArchiveRestore(id)
	return s.queued(item, err)
}

func (s *management) Delete(ctx context.Context, id int64) (*dto.TaskArchive, error) {
	item, err := s.store.QueueTaskArchiveDelete(id)
	return s.queued(item, err)
}

func (s *management) queued(item *db.TaskArchive, err error) (*dto.TaskArchive, error) {
	if err != nil {
		return nil, archiveError(err)
	}
	s.runtime.NotifyWorker()
	return archiveDTO(item), nil
}

func archiveError(err error) error {
	if errors.Is(err, db.ErrTaskArchiveNotFound) {
		return apperrors.New(apperrors.NotFound, err.Error())
	}
	for _, conflict := range []error{db.ErrTaskArchiveIneligible, db.ErrTaskArchiveQueued, db.ErrTaskArchiveDependent, db.ErrTaskArchiveState, db.ErrTaskArchiveDeleteBlocked} {
		if errors.Is(err, conflict) {
			return apperrors.New(apperrors.Conflict, err.Error())
		}
	}
	return err
}
