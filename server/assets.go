package server

import "github.com/Autumn-27/artex/db"

func (s *Server) assetStore() db.AssetStore {
	if s.m.pg == nil {
		return nil
	}
	return s.m.pg.Assets()
}
