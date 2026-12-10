package server

import (
	"github.com/Autumn-27/norma/llm"

	llmclient "github.com/Autumn-27/artex/builder/llm/client"
	"github.com/Autumn-27/artex/component/intercept"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/guard"
	dbcompat "github.com/Autumn-27/artex/internal/compat/database"
	"github.com/Autumn-27/artex/internal/interceptruntime"
	"github.com/google/uuid"
)

// chatGuard returns a guard wired with the manager's interceptor, used for chat
// conversations. Called once per applyLLM so a new LLM config always gets a fresh guard.
func (s *Server) chatGuard() *guard.Guard {
	return guard.NewWithInterceptor(s.m.interceptor)
}

// wireInterceptModels exposes the existing shared providers; it makes no model
// selection, sends no request and interprets no review decision.
func (s *Server) wireInterceptModels() {
	s.m.interceptModels.SetResolver(func(id int64) (llm.Provider, bool) {
		provider, _, ok := s.providerForProfile(id)
		return provider, ok
	})
}

// initIntercept publishes resources once while Manager still owns their lifecycle.
func (m *Manager) initIntercept() error {
	cfg := &config.Config{RuntimeID: uuid.NewString()}
	releaseDB, err := dbcompat.Register(cfg, m.pg)
	if err != nil {
		return err
	}
	state := &interceptruntime.State{}
	releaseState, err := interceptruntime.Bind(cfg, state)
	if err != nil {
		releaseDB()
		return err
	}
	models := &llmclient.ReviewModels{}
	releaseModels, err := llmclient.BindReviewModels(cfg, models)
	if err != nil {
		releaseState()
		releaseDB()
		return err
	}
	service, err := intercept.New(cfg)
	if err != nil {
		releaseModels()
		releaseState()
		releaseDB()
		return err
	}
	m.interceptModels = models
	m.interceptState = state
	m.interceptor = service
	m.releaseIntercept = func() { releaseModels(); releaseState(); releaseDB() }
	return nil
}
