package api

import (
	"errors"
	"math"
	"net/http"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/watched"
)

func watchedErr(err error) error {
	if errors.Is(err, watched.ErrNotFound) {
		return errNotFound
	}
	return err
}

func optional(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

// positionIn returns how far the caller has got in a file, in seconds, or nil.
func (s *Server) positionIn(r *http.Request, itemID, fileID int64) (any, error) {
	list, err := s.Watched.Positions(r.Context(), principalOf(r).UserID, itemID)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	var episode int64
	if err := s.DB.QueryRowContext(r.Context(), `SELECT COALESCE(episode_id, 0) FROM media_files WHERE id = ?`, fileID).Scan(&episode); err != nil {
		return nil, err
	}
	for _, p := range list {
		if p.EpisodeID == episode {
			return p.Seconds, nil
		}
	}
	return nil, nil
}

type played struct {
	EpisodeID int64   `json:"episode_id"`
	Position  float64 `json:"position"`
	Duration  float64 `json:"duration"`
	Ended     bool    `json:"ended"`
}

func playedTo(r *http.Request) (in played, err error) {
	if err := decode(r, &in); err != nil {
		return in, err
	}
	const most = 1e6 // eleven days
	if in.Position < 0 || in.Duration < 0 || math.Max(in.Position, in.Duration) > most {
		return in, badRequest("that is not a place in a film")
	}
	return in, nil
}

// watchedRoutes keep what each person has watched and how far they have got.
// Every one of them reads and writes only the caller's own.
func (s *Server) watchedRoutes() {
	// The titles the caller is part-way through.
	s.handle("GET /api/v1/watched/continue", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		list, err := s.Watched.Continue(r.Context(), principalOf(r).UserID, 14)
		if err != nil {
			return err
		}
		return ok(w, list)
	})
	// What the caller has watched and begun in one title. An entry with no
	// episode is the film itself.
	s.handle("GET /api/v1/library/{id}/watched", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		uid := principalOf(r).UserID
		marks, err := s.Watched.List(r.Context(), uid, id)
		if err != nil {
			return err
		}
		positions, err := s.Watched.Positions(r.Context(), uid, id)
		if err != nil {
			return err
		}
		ms, ps := []map[string]any{}, []map[string]any{}
		for _, m := range marks {
			if m.Watched {
				ms = append(ms, map[string]any{"episode_id": optional(m.EpisodeID), "watched_at": m.WatchedAt, "source": m.Source})
			}
		}
		for _, p := range positions {
			ps = append(ps, map[string]any{"episode_id": optional(p.EpisodeID), "position": p.Seconds, "duration": p.Duration})
		}
		return ok(w, map[string]any{"watched": ms, "positions": ps})
	})
	// Mark a film, or some episodes of a series, by hand.
	s.handle("PUT /api/v1/library/{id}/watched", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		var in struct {
			Watched    *bool   `json:"watched"`
			EpisodeIDs []int64 `json:"episode_ids"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		if in.Watched == nil {
			return badRequest("say whether it has been watched")
		}
		refs := []watched.Ref{}
		for _, e := range in.EpisodeIDs {
			if e < 1 {
				return errNotFound
			}
			refs = append(refs, watched.Ref{ItemID: id, EpisodeID: e})
		}
		if len(refs) == 0 {
			refs = append(refs, watched.Ref{ItemID: id})
		}
		uid := principalOf(r).UserID
		if *in.Watched {
			_, err = s.Watched.MarkWatched(r.Context(), uid, refs, 0, watched.SourceMarrow)
		} else {
			_, err = s.Watched.MarkUnwatched(r.Context(), uid, refs, watched.SourceMarrow)
		}
		if err != nil {
			return watchedErr(err)
		}
		return noContent(w)
	})
	// Forget where the caller is in a title. Watched marks stay.
	s.handle("DELETE /api/v1/library/{id}/position", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		if err := s.Watched.Forget(r.Context(), principalOf(r).UserID, id); err != nil {
			return err
		}
		return noContent(w)
	})
	// The same report for a download being watched before it is in the
	// library. A series needs the episode.
	s.handle("PUT /api/v1/library/{id}/position", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		in, err := playedTo(r)
		if err != nil {
			return err
		}
		if err := s.Watched.SaveItemPosition(r.Context(), principalOf(r).UserID, watched.Ref{ItemID: id, EpisodeID: in.EpisodeID}, in.Position, in.Duration, in.Ended); err != nil {
			return watchedErr(err)
		}
		return noContent(w)
	})
	// The player reports how far it has got, every few seconds and on leaving.
	s.handle("PUT /api/v1/files/{id}/position", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		in, err := playedTo(r)
		if err != nil {
			return err
		}
		if err := s.Watched.SavePosition(r.Context(), principalOf(r).UserID, id, in.Position, in.Duration, in.Ended); err != nil {
			return watchedErr(err)
		}
		return noContent(w)
	})
}
