package skillsyncruntime

import (
	"context"
	"errors"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
)

// syncer is the business interface used by the management API. The published
// object is the same service used by cron; it contains no Server callbacks.
type syncer interface {
	Root() string
	Status() dto.SkillSyncStatus
	Start(context.Context) error
}

// Source keeps manual synchronization tied to the application lifetime.
// It borrows the service; only its lifecycle owner may stop that service.
type Source struct {
	ctx    context.Context
	root   string
	syncer syncer
}

func (s *Source) Root() string {
	if s.syncer == nil {
		return s.root
	}
	return s.syncer.Root()
}

func (s *Source) Status() (dto.SkillSyncStatus, bool) {
	if s.syncer == nil {
		return dto.SkillSyncStatus{}, false
	}
	return s.syncer.Status(), true
}

func (s *Source) Start() error {
	if s.syncer == nil {
		return errors.New("Skill Git 同步未初始化")
	}
	return s.syncer.Start(s.ctx)
}

var sources sync.Map

// Bind publishes an existing service without constructing or starting another
// one. Release removes access after the owner has stopped its resource users.
func Bind(cfg *config.Config, ctx context.Context, syncer syncer) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("skill runtime ID is required")
	}
	if ctx == nil {
		return nil, errors.New("skill application context is required")
	}
	id := cfg.RuntimeID
	source := &Source{ctx: ctx, root: cfg.SkillDir, syncer: syncer}
	if _, loaded := sources.LoadOrStore(id, source); loaded {
		return nil, errors.New("skill runtime is already registered")
	}
	return func() { sources.CompareAndDelete(id, source) }, nil
}

func Get(cfg *config.Config) (*Source, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("skill runtime ID is required")
	}
	value, ok := sources.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("skill runtime is not initialized")
	}
	return value.(*Source), nil
}
