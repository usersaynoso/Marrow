package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/watch"
)

// watchRoutes let a player read a film or episode while qBittorrent or
// NZBGet is still downloading it. {id} is the queue row's own id, so a
// player needs no torrent hash or NZBGet number.
//
// All three take an optional season and episode, to choose a file in a
// season pack. They need the same access as the queue itself.
func (s *Server) watchRoutes() {
	// Put the download into a watchable order, then say where it stands.
	// Safe to call again and again.
	s.handle("POST /api/v1/queue/{id}/watch", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, season, episode, err := watchTarget(r)
		if err != nil {
			return err
		}
		st, err := s.Watch.Prepare(r.Context(), id, season, episode)
		if err != nil {
			return watchErr(err)
		}
		return writeJSONOK(w, st)
	})
	s.handle("GET /api/v1/queue/{id}/watch", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, season, episode, err := watchTarget(r)
		if err != nil {
			return err
		}
		st, err := s.Watch.Status(r.Context(), id, season, episode)
		if err != nil {
			return watchErr(err)
		}
		return writeJSONOK(w, st)
	})
	// Which file an episode is, when Marrow could not tell.
	s.handle("POST /api/v1/queue/{id}/watch/choose", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, season, episode, err := watchTarget(r)
		if err != nil {
			return err
		}
		var in struct {
			File string `json:"file"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		if err := s.Watch.Choose(r.Context(), id, season, episode, in.File); err != nil {
			return watchErr(err)
		}
		return noContent(w)
	})
	// The bytes, by Range. http.ServeContent cannot do this: the file has
	// holes, and its size may not be known yet.
	s.handle("GET /api/v1/queue/{id}/watch/stream", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, season, episode, err := watchTarget(r)
		if err != nil {
			return err
		}
		return watchErr(s.Watch.Stream(w, r, id, season, episode))
	})
}

func writeJSONOK(w http.ResponseWriter, v any) error {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, v)
	return nil
}

// watchTarget reads the queue id and the optional season and episode.
// Both must be given for either to count; -1 means "not given".
func watchTarget(r *http.Request) (id int64, season, episode int, err error) {
	if id, err = pathID(r, "id"); err != nil {
		return 0, 0, 0, err
	}
	num := func(name string) (int, error) {
		v := r.URL.Query().Get(name)
		if v == "" {
			return -1, nil
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 100000 {
			return 0, badRequest("%s must be a whole number", name)
		}
		return n, nil
	}
	if season, err = num("season"); err != nil {
		return 0, 0, 0, err
	}
	if episode, err = num("episode"); err != nil {
		return 0, 0, 0, err
	}
	if season < 0 || episode < 0 {
		season, episode = -1, -1
	}
	return id, season, episode, nil
}

func watchErr(err error) error {
	var we *watch.Error
	if errors.As(err, &we) {
		return errf(we.Code, "%s", we.Msg)
	}
	return err
}
