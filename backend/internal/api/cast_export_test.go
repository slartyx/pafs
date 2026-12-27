package api

import "plainaudiofs/internal/cast"

// CastLibrary gives the tests what the cast sessions store and read.
func (s *Server) CastLibrary() cast.Library { return castLibrary{s} }
