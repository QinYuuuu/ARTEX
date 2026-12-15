package startup

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/exploration"
	"github.com/Autumn-27/artex/component/intercept"
	"github.com/Autumn-27/artex/component/siderequest"
	"github.com/Autumn-27/artex/component/tasks"
	"github.com/Autumn-27/artex/db"
	chatruntime "github.com/Autumn-27/artex/internal/runtime/chat"
	convruntime "github.com/Autumn-27/artex/internal/runtime/conversation"
	"github.com/Autumn-27/artex/internal/runtime/hosttool"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	modelassembly "github.com/Autumn-27/artex/internal/runtime/llm/assembly"
	notifyruntime "github.com/Autumn-27/artex/internal/runtime/notify"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	skillsyncruntime "github.com/Autumn-27/artex/internal/runtime/skillsync"
	toolruntime "github.com/Autumn-27/artex/internal/runtime/tool"
	trafficruntime "github.com/Autumn-27/artex/internal/runtime/traffic"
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
	maintenance component.SideRequestMaintenance
	evidence    component.FindingEvidence
	agents      *llmruntime.TaskExecution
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
		releases = append(releases, b.maintenance.Flush)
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
	side = sideruntime.New(ctx, &life.users)
	if err := releases.add(sideruntime.Bind(cfg, ctx, side)); err != nil {
		return err
	}
	var err error
	b.maintenance, err = siderequest.NewMaintenance(cfg)
	if err != nil {
		return fmt.Errorf("initialize side request maintenance: %w", err)
	}
	if err := releases.add(notifyruntime.Register(cfg)); err != nil {
		return err
	}

	policy, err := intercept.New(cfg)
	if err != nil {
		return err
	}
	if err := b.bindTasks(s, side, policy, releases); err != nil {
		return err
	}
	triggerState, err := triggerruntime.New(ctx, &life.users)
	if err != nil {
		return err
	}
	if err := releases.add(triggerruntime.Bind(cfg, triggerState)); err != nil {
		return err
	}
	if err := releases.add(skillsyncruntime.Bind(cfg, ctx, b.skills)); err != nil {
		return err
	}
	proxy, err := trafficruntime.Lookup(cfg)
	if err != nil {
		return err
	}
	runner := hosttool.CustomRunner{Dir: s.dir, Proxy: proxy}
	if err := releases.add(toolruntime.Bind(cfg, hosttool.Catalog(), runner)); err != nil {
		return err
	}
	if err := releases.add(settingsruntime.Bind(cfg, proxy.Settings)); err != nil {
		return err
	}
	b.evidence, err = exploration.NewFindingEvidence(cfg, s.dir)
	if err != nil {
		return err
	}
	tools := hosttool.Resources{Context: ctx, Evidence: b.evidence, Sync: b.skills, Runner: runner}
	if s.pg != nil {
		tools.Engine = s.scheduler.Engine()
	}
	if err := releases.add(modelassembly.Bind(cfg, s.models, b.agents, policy, tools)); err != nil {
		return err
	}
	// NewGoals resolves the model operation from the task binding above.
	goals, err := tasks.NewGoals(cfg)
	if err != nil {
		return err
	}
	s.scheduler.SetGoals(goals)
	return nil
}

func (b *runtimeBindings) bindChats(s *Setup, turns *chatruntime.State, releases *runtimeReleases) error {
	if err := releases.add(chatruntime.Bind(s.runtimeConfig, turns, llmruntime.TaskChatExecution{
		Context: b.ctx, Models: b.agents, Admission: s.scheduler, Sessions: db.NewMainSessionStoreWithDB(s.pg),
	})); err != nil {
		return err
	}
	return releases.add(convruntime.Bind(s.runtimeConfig, b.ctx, &convruntime.State{}, llmruntime.ConversationExecution{
		Admission: &s.life.users, Models: &b.agents.Execution,
	}))
}
