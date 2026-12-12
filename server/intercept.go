package server

import (
	"github.com/Autumn-27/artex/guard"
	"github.com/Autumn-27/norma/llm"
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
		provider, _, ok := s.modelRuntime().ProviderForProfile(id)
		return provider, ok
	})
}
