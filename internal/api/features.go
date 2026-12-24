package api

// featureRoutes registers every route beyond auth and events. Each feature
// area adds its routes from its own file.
func (s *Server) featureRoutes() {
	s.metadataRoutes()
	s.presetRoutes()
	s.libraryRoutes()
	s.itemRoutes()
	s.requestRoutes()
	s.listRoutes()
	s.portalRoutes()
	s.updateRoutes()
	s.watchRoutes()
	s.watchPlayerRoutes()
	s.watchedRoutes()
	s.traktRoutes()
	s.tidyRoutes()
	s.activityRoutes()
	s.taskRoutes()
	s.phase3Routes()
	s.desktopRoutes()
}
