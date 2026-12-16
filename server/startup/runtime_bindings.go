package startup

import (
	"context"
	"errors"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/exploration"
	"github.com/Autumn-27/artex/component/skillsync"
	"github.com/Autumn-27/artex/internal/runtime/hosttool"
	"github.com/Autumn-27/artex/internal/runtime/intercept"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	notifyruntime "github.com/Autumn-27/artex/internal/runtime/notify"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	skillsyncruntime "github.com/Autumn-27/artex/internal/runtime/skillsync"
	triggerruntime "github.com/Autumn-27/artex/internal/runtime/trigger"
)

// runtimeBindings exists only during startup. Published callbacks retain
// their own dependencies, never the whole assembly.
type runtimeBindings struct {
	jobs        Reconciler
	once        sync.Once
	err         error
	ctx         context.Context
	skills      component.SkillSync
	skillWorker *skillsyncruntime.Worker
	side        *sideruntime.State
	evidence    component.FindingEvidence
	agents      *llmruntime.Execution
}

func (b *runtimeBindings) bind(s *Setup) error {
	b.once.Do(func() {
		life := s.life
		life.mu.Lock()
		defer life.mu.Unlock()
		if life.closed {
			b.err = errors.New("server resource owner is closed")
			return
		}
		var releases runtimeReleases
		if b.err = b.register(s, &releases); b.err != nil {
			releases.release()
			return
		}
		// A final write can outlive the periodic worker. Flush before unbinding.
		releases = append(releases, b.side.Flush)
		life.bindings = releases
	})
	return b.err
}

func (b *runtimeBindings) register(s *Setup, releases *runtimeReleases) error {
	cfg, life := s.runtimeConfig, s.life
	var side *sideruntime.State
	if s.pg != nil {
		b.ctx = sideruntime.WithPublisher(b.ctx, func(snapshot dto.SideQuestionSnapshot) {
			side.PublishSnapshot(snapshot)
		})
	}
	ctx := b.ctx
	side = sideruntime.New(ctx, life.userGroup(), s.models, cfg.SideRequestOutputTokens)
	b.side = side
	if err := releases.add(sideruntime.Bind(cfg, ctx, side)); err != nil {
		return err
	}
	if err := releases.add(notifyruntime.Register(cfg)); err != nil {
		return err
	}

	policy, err := intercept.LookupPolicy(cfg)
	if err != nil {
		return err
	}
	triggerState, err := triggerruntime.New(ctx, life.userGroup())
	if err != nil {
		return err
	}
	if err := releases.add(triggerruntime.Bind(cfg, triggerState)); err != nil {
		return err
	}
	if err := releases.add(skillsyncruntime.Bind(cfg, ctx, b.skillWorker)); err != nil {
		return err
	}
	if b.skillWorker != nil {
		b.skills, err = skillsync.New(cfg)
		if err != nil {
			return err
		}
	}
	runner, err := hosttool.NewCustomRunner(cfg)
	if err != nil {
		return err
	}
	if err := releases.add(settingsruntime.Bind(cfg, runner.Proxy.Settings)); err != nil {
		return err
	}
	b.evidence, err = exploration.NewFindingEvidence(cfg, s.dir)
	if err != nil {
		return err
	}
	return b.bindTasks(s, policy, runner, releases)
}
