package server

import (
	"github.com/Autumn-27/artex/component/intercept"
	"github.com/Autumn-27/artex/config"
	trafficcompat "github.com/Autumn-27/artex/internal/compat/traffic"
	"github.com/Autumn-27/artex/internal/interceptruntime"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	"github.com/google/uuid"
)

// initRuntimeBindings publishes the bindings released after all server users exit.
func (m *Manager) initRuntimeBindings() (func(), error) {
	cfg := &config.Config{RuntimeID: uuid.NewString()}
	state := &interceptruntime.State{}
	releaseState, err := interceptruntime.Bind(cfg, state)
	if err != nil {
		return nil, err
	}
	models := &llmruntime.ReviewModels{}
	releaseModels, err := llmruntime.BindReviewModels(cfg, models)
	if err != nil {
		releaseState()
		return nil, err
	}
	service, err := intercept.New(cfg)
	if err != nil {
		releaseModels()
		releaseState()
		return nil, err
	}
	m.interceptModels = models
	m.interceptState = state
	m.interceptor = service
	releaseTraffic, err := trafficcompat.Register(cfg, m.trafficBindings())
	if err != nil {
		releaseModels()
		releaseState()
		return nil, err
	}
	m.resourceConfig = cfg
	return func() { releaseTraffic(); releaseModels(); releaseState() }, nil
}
