package cron

import (
	"context"
	"time"
)

type skillPoller interface {
	Poll(context.Context)
	Stop()
}

func (g *Manager) StartSkillSync(ctx context.Context, skills skillPoller) bool {
	return g.Go(ctx, "skill-sync", func(ctx context.Context) {
		defer skills.Stop()
		skills.Poll(ctx)
		Every(ctx, 10*time.Second, skills.Poll)
	})
}
