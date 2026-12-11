package server

import (
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/norma/llm"
)

func (s *Server) poolForActive(id int64, p llm.Provider, cfg dto.ModelConfig) llm.Provider {
	if s.m == nil && s.models == nil {
		return p
	}
	return s.modelRuntime().PoolForActive(id, p, cfg)
}
func (s *Server) poolForBinding(id int64, p llm.Provider, cfg dto.ModelConfig) llm.Provider {
	if s.m == nil && s.models == nil {
		return p
	}
	return s.modelRuntime().PoolForBinding(id, p, cfg)
}
