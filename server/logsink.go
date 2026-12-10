package server

import "github.com/Autumn-27/artex/internal/logruntime"

// Startup owns the persistence worker. HTTP construction only borrows the runtime.
func (s *Server) startLogPersistence() {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	if s.m.sideRequestsClosed || s.m.stopLogPersistence != nil {
		return
	}
	s.m.stopLogPersistence = logruntime.StartPersistence(s.ctx, s.m.pg)
}
