package api

import (
	"errors"
	"net/http"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/release"
	"github.com/usersaynoso/marrow/internal/scoring"
)

func (s *Server) presetRoutes() {
	s.handle("GET /api/v1/presets", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		list, err := s.Presets.List(r.Context())
		if err != nil {
			return err
		}
		return ok(w, list)
	})
	s.handle("GET /api/v1/presets/{id}", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		p, err := s.Presets.Get(r.Context(), id)
		if err != nil {
			return presetErr(err)
		}
		return ok(w, p)
	})
	save := func(w http.ResponseWriter, r *http.Request, id int64) error {
		var p scoring.Preset
		if id > 0 {
			cur, err := s.Presets.Get(r.Context(), id)
			if err != nil {
				return presetErr(err)
			}
			p = *cur // unsent fields keep their value
			p.MaxGBPerHour, p.MinBytes, p.MaxBytes = nil, nil, nil
		} else {
			p.HardBlocks = scoring.DefaultHardBlocks()
		}
		if err := decode(r, &p); err != nil {
			return err
		}
		p.ID = id
		if id == 0 {
			p.Builtin = false
		}
		if err := s.Presets.Save(r.Context(), &p); err != nil {
			return presetErr(err)
		}
		s.audit(r, "preset.save", p.Name, nil)
		out, err := s.Presets.Get(r.Context(), p.ID)
		if err != nil {
			return err
		}
		return ok(w, out)
	}
	s.handle("POST /api/v1/presets", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error { return save(w, r, 0) })
	s.handle("PUT /api/v1/presets/{id}", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		return save(w, r, id)
	})
	s.handle("POST /api/v1/presets/{id}/clone", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		var in struct {
			Name string `json:"name"`
		}
		_ = decode(r, &in)
		p, err := s.Presets.Clone(r.Context(), id, in.Name)
		if err != nil {
			return presetErr(err)
		}
		s.audit(r, "preset.clone", p.Name, nil)
		return ok(w, p)
	})
	s.handle("DELETE /api/v1/presets/{id}", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		if err := s.Presets.Delete(r.Context(), id); err != nil {
			return presetErr(err)
		}
		s.audit(r, "preset.delete", r.PathValue("id"), nil)
		return noContent(w)
	})
	// Parse a release title: the same parser the grabber uses.
	s.handle("POST /api/v1/release/parse", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			Title string `json:"title"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		return ok(w, release.Parse(in.Title))
	})
	// Try release titles against a preset, saved or not, and see the verdicts.
	s.handle("POST /api/v1/presets/evaluate", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			PresetID       int64           `json:"preset_id"`
			Preset         *scoring.Preset `json:"preset"`
			RuntimeMinutes int             `json:"runtime_minutes"`
			OriginalLang   string          `json:"original_language"`
			Candidates     []struct {
				Title   string  `json:"title"`
				SizeGB  float64 `json:"size_gb"`
				Seeders *int    `json:"seeders"`
			} `json:"candidates"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		p := in.Preset
		if p == nil {
			var err error
			if p, err = s.Presets.Get(r.Context(), in.PresetID); err != nil {
				return presetErr(err)
			}
		} else if err := p.Validate(); err != nil {
			return badRequest("%v", err)
		}
		if in.RuntimeMinutes <= 0 {
			in.RuntimeMinutes = 120
		}
		cands := make([]*scoring.Candidate, 0, len(in.Candidates))
		for _, c := range in.Candidates {
			if c.Title == "" {
				continue
			}
			cands = append(cands, &scoring.Candidate{Title: c.Title, Release: release.Parse(c.Title), SizeBytes: int64(c.SizeGB * (1 << 30)), Protocol: "torrent", Seeders: c.Seeders})
		}
		ranked := scoring.Rank(p, cands, scoring.Context{RuntimeSeconds: in.RuntimeMinutes * 60, OriginalLanguage: in.OriginalLang})
		_, maxBytes := p.SizeLimits(in.RuntimeMinutes * 60)
		return ok(w, map[string]any{"ranked": ranked, "max_bytes": maxBytes})
	})
}

func presetErr(err error) error {
	if errors.Is(err, scoring.ErrNotFound) {
		return errNotFound
	}
	return badRequest("%v", err)
}
