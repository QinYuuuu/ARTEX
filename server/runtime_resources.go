package server

import (
	"github.com/Autumn-27/artex/component/intercept"
	"github.com/Autumn-27/artex/config"
	trafficcompat "github.com/Autumn-27/artex/internal/compat/traffic"
	"github.com/Autumn-27/artex/internal/interceptruntime"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	"github.com/google/uuid"
)

// initRuntimeBindings publishes resources once while Manager still owns their lifecycle.
func (m *Manager) initRuntimeBindings() error {
	cfg := &config.Config{RuntimeID: uuid.NewString()}
	state := &interceptruntime.State{}
	releaseState, err := interceptruntime.Bind(cfg, state)
	if err != nil {
		return err
	}
	models := &llmruntime.ReviewModels{}
	releaseModels, err := llmruntime.BindReviewModels(cfg, models)
	if err != nil {
		releaseState()
		return err
	}
	service, err := intercept.New(cfg)
	if err != nil {
		releaseModels()
		releaseState()
		return err
	}
	m.interceptModels = models
	m.interceptState = state
	m.interceptor = service
	releaseTraffic, err := trafficcompat.Register(cfg, m.trafficBindings())
	if err != nil {
		releaseModels()
		releaseState()
		return err
	}
	m.resourceConfig = cfg
	m.releaseRuntimeBindings = func() { releaseTraffic(); releaseModels(); releaseState() }
	return nil
}
