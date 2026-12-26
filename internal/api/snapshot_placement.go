package api

// ProjectPlacement is where a project runs and how many runs it may have at once.
type ProjectPlacement struct {
	Project     string
	Host        string
	MaxParallel int
}

// placement is every configured project's host and max_parallel, none without the Placement function.
func (s *Server) placement() []ProjectPlacement {
	if s.cfg.Placement == nil {
		return nil
	}
	return s.cfg.Placement()
}
