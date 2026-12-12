package server

import (
	"fmt"
	"net/http"

	"github.com/Autumn-27/artex/api/router"
)

// Handler forwards the application's build version while router owns registration.
func (s *Server) Handler(version string) http.Handler {
	cfg, err := s.httpConfig()
	if err != nil {
		panic(fmt.Errorf("initialize HTTP config: %w", err))
	}
	handler, err := router.New(cfg, s.m.dir, version, s.jwtKey)
	if err != nil {
		panic(fmt.Errorf("initialize router: %w", err))
	}
	return handler
}
