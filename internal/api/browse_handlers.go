package api

import (
	"net/http"
	"slices"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/metadata"
)

func browseType(r *http.Request) (string, error) {
	switch t := r.URL.Query().Get("type"); t {
	case "", "movie":
		return "movie", nil
	case "tv":
		return t, nil
	}
	return "", badRequest("the type must be movie or tv")
}

const (
	// browseFill is how many new titles make a full page: what TMDB sends.
	browseFill = 20
	// browseMost is how many TMDB pages one request may read to find them.
	browseMost = 5
)

// known reports whether a browse result is nothing new to the person asking:
// in the library already, excluded, or, for someone who can only ask for
// titles, already asked for.
func known(row map[string]any, requester bool) bool {
	if row["library_id"] != nil || row["excluded"] == true {
		return true
	}
	return requester && (row["request_status"] == "pending" || row["request_status"] == "approved")
}

// browseMetadata serves one page of a list to browse: trending, popular, top
// rated, upcoming, or everything in a genre. With hide_known=1 it leaves out
// what is known already and reads on to fill the gaps, so the page in the
// answer is the last one read, and the next to ask for is the one after it.
func (s *Server) browseMetadata(w http.ResponseWriter, r *http.Request) error {
	mediaType, err := browseType(r)
	if err != nil {
		return err
	}
	list, genre, page := r.URL.Query().Get("list"), queryInt(r, "genre", 0), queryInt(r, "page", 1)
	if list == "" {
		list = "trending"
	}
	switch {
	case !slices.Contains(metadata.BrowseLists, list):
		return badRequest("unknown list %q", list)
	case list == "genre" && genre < 1:
		return badRequest("choose a genre")
	case page < 1 || page > metadata.MaxBrowsePage:
		return badRequest("the page must be between 1 and %d", metadata.MaxBrowsePage)
	}
	hide := r.URL.Query().Get("hide_known") == "1"
	who := principalOf(r)
	requester := who != nil && !who.Role.AtLeast(auth.RoleEditor)
	results, seen := []map[string]any{}, map[any]bool{}
	for read := 1; ; read++ {
		p, err := s.Meta.BrowsePage(r.Context(), mediaType, list, int64(genre), page)
		if err != nil {
			if len(results) == 0 {
				return metaErr(err)
			}
			// Send what was found. Asking for more starts at the page that failed.
			return ok(w, map[string]any{"results": results, "page": page - 1, "total_pages": page})
		}
		for _, row := range s.annotate(r, p.Results) {
			// Lists shift while they are read, so a title can come round twice.
			if seen[row["tmdb_id"]] || (hide && known(row, requester)) {
				continue
			}
			seen[row["tmdb_id"]] = true
			results = append(results, row)
		}
		if !hide || len(results) >= browseFill || read >= browseMost || page >= p.TotalPages {
			return ok(w, map[string]any{"results": results, "page": p.Page, "total_pages": p.TotalPages})
		}
		page++
	}
}

func (s *Server) metadataGenres(w http.ResponseWriter, r *http.Request) error {
	mediaType, err := browseType(r)
	if err != nil {
		return err
	}
	genres, err := s.Meta.Genres(r.Context(), mediaType)
	if err != nil {
		return metaErr(err)
	}
	return ok(w, genres)
}
