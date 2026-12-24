package api

// featureRoutes registers every route beyond auth and events. Each feature
// area adds its routes from its own file.
func (s *Server) featureRoutes() {
	s.metadataRoutes()
	s.presetRoutes()
	s.libraryRoutes()
	s.requestRoutes()
	s.listRoutes()
	s.portalRoutes()
	s.updateRoutes()
	s.watchRoutes()
	s.watchPlayerRoutes()
	s.tidyRoutes()
	s.taskRoutes()
	s.phase3Routes()
	s.desktopRoutes()
}
