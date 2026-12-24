package player

import "context"

// Neighbour is the episode before or after the one being played.
type Neighbour struct {
	FileID  int64  `json:"file_id"`
	Season  int    `json:"season_number"`
	Episode int    `json:"episode_number"`
	Title   string `json:"title"`
}

// Neighbours finds the closest episodes with a file on either side of a
// file, in aired order and across seasons. Specials follow only specials. A
// file that holds several episodes is one stop, not several.
func (s *Service) Neighbours(ctx context.Context, fileID int64) (prev, next *Neighbour, err error) {
	find := func(cmp, dir string) (*Neighbour, error) {
		rows, err := s.Files.DB.QueryContext(ctx, `
			SELECT f.id, e.season_number, e.episode_number, e.title
			FROM media_files me JOIN episodes c ON c.id = me.episode_id
			JOIN episodes e ON e.media_item_id = c.media_item_id AND (e.season_number, e.episode_number) `+cmp+` (c.season_number, c.episode_number) AND (e.season_number = 0) = (c.season_number = 0)
			JOIN media_files f ON f.episode_id = e.id AND f.trashed_at IS NULL AND NOT (f.storage_key = me.storage_key AND f.storage_backend_id IS me.storage_backend_id)
			WHERE me.id = ? ORDER BY e.season_number `+dir+`, e.episode_number `+dir+`, f.storage_key, f.id LIMIT 1`, fileID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		if !rows.Next() {
			return nil, rows.Err()
		}
		var n Neighbour
		if err := rows.Scan(&n.FileID, &n.Season, &n.Episode, &n.Title); err != nil {
			return nil, err
		}
		return &n, nil
	}
	if prev, err = find("<", "DESC"); err != nil {
		return nil, nil, err
	}
	next, err = find(">", "ASC")
	return prev, next, err
}
