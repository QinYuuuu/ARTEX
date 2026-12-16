package siderequest

import (
	"context"
	"errors"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
)

// Runtime exposes commands and queries without exposing the run registry,
// cancellation functions or provider instances.
type Runtime interface {
	Reserve() (Admission, error)
	LatestSnapshot(dto.SideQuestionParent) *dto.SideQuestionSnapshot
	CheckModel(dto.SideQuestionModel) error
	Cancel(string)
	Clear(context.Context, dto.SideQuestionParent) error
	CancelConversation(int64)
	CancelWorker(string, int64, int64)
	DrainTask(context.Context, string) error
}

// Admission is a single submission. Reserve serializes the deletion and
// idempotency checks with Clear and DrainTask. Prepare pins the model before
// mention expansion. Begin consumes the reservation, including on failure.
type Admission interface {
	Prepare(dto.SideQuestionSnapshot) error
	Begin(context.Context, dto.SideRequestInput, string) (*dto.SideRequest, error)
	Abort()
}

type admission struct {
	state    *State
	parent   context.Context
	release  func()
	provider llm.Provider
	snapshot dto.SideQuestionSnapshot
}

func (s *State) Reserve() (Admission, error) {
	parent, release, ok := s.users.Begin(s.ctx)
	if !ok {
		return nil, apperrors.New(apperrors.Unavailable, "server is stopping")
	}
	if err := s.lock(parent); err != nil {
		release()
		return nil, apperrors.New(apperrors.Unavailable, "server is stopping")
	}
	return &admission{state: s, parent: parent, release: release}, nil
}

func (a *admission) Abort() {
	if a.release != nil {
		a.state.unlock()
		a.release()
		a.release = nil
	}
}

func (a *admission) Prepare(snapshot dto.SideQuestionSnapshot) error {
	if a.release == nil || a.provider != nil {
		return errors.New("invalid side request reservation")
	}
	provider, err := a.state.provider(snapshot.Model)
	if err != nil {
		return apperrors.New(apperrors.Conflict, err.Error())
	}
	count, busy := a.state.occupancy(snapshot.Parent.Key())
	if busy {
		return apperrors.New(apperrors.Conflict, db.ErrSideBusy.Error())
	}
	if count >= 4 {
		return apperrors.New(apperrors.RateLimited, "旁路请求已达并发上限，请稍后重试")
	}
	// Take ownership before the caller can reuse its submission data.
	snapshot.Request, err = CloneRequest(snapshot.Request)
	if err != nil {
		return err
	}
	a.provider, a.snapshot = provider, snapshot
	return nil
}

func (a *admission) Begin(ctx context.Context, in dto.SideRequestInput, question string) (*dto.SideRequest, error) {
	defer a.Abort()
	if a.release == nil || a.provider == nil {
		return nil, errors.New("side request is not prepared")
	}
	s, snap := a.state, a.snapshot
	if err := s.store.SaveSnapshot(ctx, snap); err != nil {
		return nil, err
	}
	row, created, err := s.store.Start(ctx, snap, in.ClientID, in.Question)
	if err != nil {
		return nil, apperrors.New(apperrors.Conflict, err.Error())
	}
	if !created {
		return row, nil
	}

	// Publish cancellation before releasing the command lock. The worker owns
	// a copy of the initial row and never retains the request context.
	runCtx, cancel := context.WithTimeout(a.parent, 120*time.Second)
	entry := run{parent: snap.Parent, cancel: cancel, done: make(chan struct{})}
	s.mu.Lock()
	s.runs[row.ID] = entry
	s.mu.Unlock()
	release, provider := a.release, a.provider
	a.release = nil
	go func(initial dto.SideRequest) {
		defer release()
		defer func() {
			cancel()
			s.mu.Lock()
			delete(s.runs, initial.ID)
			close(entry.done)
			s.mu.Unlock()
		}()
		s.run(runCtx, cancel, initial, snap.Parent, provider, snap, question)
	}(*row)
	s.unlock()
	return row, nil
}
