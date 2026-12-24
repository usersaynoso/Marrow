package api

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/library"
	"github.com/usersaynoso/marrow/internal/metadata"
	"github.com/usersaynoso/marrow/internal/netguard"
	"github.com/usersaynoso/marrow/internal/requests"
	"github.com/usersaynoso/marrow/internal/secrets"
)

func (s *Server) metadataRoutes() {
	s.handle("GET /api/v1/settings/metadata", auth.RoleAdmin, s.getMetadataSettings)
	s.handle("PUT /api/v1/settings/metadata", auth.RoleAdmin, s.putMetadataSettings)
	s.handle("POST /api/v1/settings/metadata/test", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		return ok(w, s.Meta.Test(r.Context()))
	})
	s.handle("GET /api/v1/metadata/search", auth.RoleRequester, s.searchMetadata)
	s.handle("GET /api/v1/metadata/browse", auth.RoleRequester, s.browseMetadata)
	s.handle("GET /api/v1/metadata/genres", auth.RoleRequester, s.metadataGenres)
	s.handle("GET /api/v1/metadata/{type}/{id}", auth.RoleRequester, s.getMetadata)
	s.handle("GET /api/v1/img/tmdb/{size}/{file}", auth.RoleViewer, s.getImage)
}

// metaErr maps provider errors onto useful HTTP answers.
func metaErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, metadata.ErrNoKey):
		return errf(http.StatusPreconditionFailed, "%v", err)
	case errors.Is(err, metadata.ErrNotFound), errors.Is(err, library.ErrNotFound), errors.Is(err, requests.ErrNotFound):
		return errNotFound
	}
	return errf(http.StatusBadGateway, "%v", err)
}

func (s *Server) getMetadataSettings(w http.ResponseWriter, r *http.Request) error {
	c := s.MetadataConfig(r.Context())
	mask := func(v string) string {
		if v == "" {
			return ""
		}
		return secrets.Mask
	}
	return ok(w, map[string]any{
		"tmdb_api_key": mask(c.TMDBKey), "tvdb_api_key": mask(c.TVDBKey), "language": c.Language, "region": c.Region,
		"configured": s.Meta.Configured(), "attribution": metadata.Attribution,
	})
}

func (s *Server) putMetadataSettings(w http.ResponseWriter, r *http.Request) error {
	var in metadata.Config
	if err := decode(r, &in); err != nil {
		return err
	}
	cur := s.MetadataConfig(r.Context())
	if in.TMDBKey == secrets.Mask {
		in.TMDBKey = cur.TMDBKey
	}
	if in.TVDBKey == secrets.Mask {
		in.TVDBKey = cur.TVDBKey
	}
	in.ProxyURL = cur.ProxyURL // reserved: not user-settable in v1
	if err := s.SaveMetadataConfig(r.Context(), in); err != nil {
		return err
	}
	s.Meta.PurgeCache(r.Context(), true)
	s.audit(r, "settings.metadata", "", nil)
	return s.getMetadataSettings(w, r)
}

// annotate marks each result with what Marrow already knows about it.
func (s *Server) annotate(r *http.Request, sums []metadata.Summary) []map[string]any {
	ctx := r.Context()
	p := principalOf(r)
	out := make([]map[string]any, 0, len(sums))
	for _, m := range sums {
		row := map[string]any{
			"media_type": m.MediaType, "tmdb_id": m.TMDBID, "title": m.Title, "original_title": m.OriginalTitle, "year": m.Year,
			"overview": m.Overview, "poster_url": m.PosterURL, "backdrop_url": m.BackdropURL, "release_date": m.ReleaseDate, "rating": m.Rating,
			"library_id": nil, "library_status": nil, "library_monitored": nil, "library_ended": nil, "request_status": nil, "excluded": false,
		}
		var id int64
		var status string
		var monitored, ended bool
		if s.DB.QueryRowContext(ctx, `SELECT id, status, monitored, COALESCE(series_status, '') = 'ended' FROM media_items WHERE media_type = ? AND tmdb_id = ?`, m.MediaType, m.TMDBID).Scan(&id, &status, &monitored, &ended) == nil {
			row["library_id"], row["library_status"] = id, status
			row["library_monitored"], row["library_ended"] = monitored, ended
		}
		var rs string
		if p != nil && s.DB.QueryRowContext(ctx, `SELECT status FROM media_requests WHERE media_type = ? AND tmdb_id = ? AND (user_id = ? OR status IN ('pending','approved')) ORDER BY id DESC LIMIT 1`, m.MediaType, m.TMDBID, p.UserID).Scan(&rs) == nil {
			row["request_status"] = rs
		}
		row["excluded"] = s.Library.Excluded(ctx, m.MediaType, m.TMDBID)
		out = append(out, row)
	}
	return out
}

func (s *Server) searchMetadata(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	sums, err := s.Meta.Search(r.Context(), q.Get("type"), q.Get("q"), queryInt(r, "year", 0))
	if err != nil {
		return metaErr(err)
	}
	return ok(w, s.annotate(r, sums))
}

func (s *Server) getMetadata(w http.ResponseWriter, r *http.Request) error {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return errNotFound
	}
	switch r.PathValue("type") {
	case "movie":
		m, err := s.Meta.Movie(r.Context(), id)
		if err != nil {
			return metaErr(err)
		}
		return ok(w, map[string]any{"item": m, "state": s.annotate(r, []metadata.Summary{m.Summary})[0]})
	case "tv":
		sr, err := s.Meta.Series(r.Context(), id)
		if err != nil {
			return metaErr(err)
		}
		return ok(w, map[string]any{"item": sr, "state": s.annotate(r, []metadata.Summary{sr.Summary})[0]})
	}
	return errNotFound
}

var (
	imgSizes = map[string]bool{"w92": true, "w154": true, "w185": true, "w342": true, "w500": true, "w780": true, "w1280": true, "original": true}
	imgFile  = regexp.MustCompile(`^[A-Za-z0-9_-]{6,64}\.(jpg|jpeg|png|webp|svg)$`)
)

// getImage proxies TMDB artwork through a disk cache, so browsers never talk
// to a third party and the CSP can stay tight.
func (s *Server) getImage(w http.ResponseWriter, r *http.Request) error {
	size, file := r.PathValue("size"), r.PathValue("file")
	if !imgSizes[size] || !imgFile.MatchString(file) {
		return errNotFound
	}
	dir := s.Cfg.Sub("cache", "img", size)
	local := filepath.Join(dir, file)
	w.Header().Set("Cache-Control", "private, max-age=2592000, immutable")
	if _, err := os.Stat(local); err == nil {
		http.ServeFile(w, r, local)
		return nil
	}
	resp, err := netguard.Get(r.Context(), netguard.Public, "https://image.tmdb.org/t/p/"+size+"/"+file)
	if err != nil {
		return errf(http.StatusBadGateway, "artwork is unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errNotFound
	}
	tmp, err := os.CreateTemp(dir, "dl-*")
	if err != nil {
		return err
	}
	_, err = io.Copy(tmp, io.LimitReader(resp.Body, 20<<20))
	tmp.Close()
	if err != nil {
		os.Remove(tmp.Name())
		return errf(http.StatusBadGateway, "artwork is unavailable")
	}
	if err := os.Rename(tmp.Name(), local); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	_ = os.Chtimes(local, time.Now(), time.Now())
	http.ServeFile(w, r, local)
	return nil
}
