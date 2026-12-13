package server

import (
	"github.com/Autumn-27/norma/llm"
)

// wireInterceptModels exposes the existing shared providers; it makes no model
// selection, sends no request and interprets no review decision.
func (s *Server) wireInterceptModels() {
	models := s.m.modelRuntime()
	s.m.interceptModels.SetResolver(func(id int64) (llm.Provider, bool) {
		provider, _, ok := models.ProviderForProfile(id)
		return provider, ok
	})
}
