package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path"
	"strings"

	"github.com/usersaynoso/marrow/internal/engine"
	"github.com/usersaynoso/marrow/internal/watch"
)

// newWatch wires "watch while downloading" to the queue, the download
// clients and the library.
func (a *App) newWatch() *watch.Service {
	w := &watch.Service{
		Row: a.watchRow,
		Client: func(ctx context.Context, id int64) (*watch.Client, error) {
			cl, cr, err := a.Engine.ClientByID(ctx, id)
			if err != nil {
				return nil, err
			}
			return &watch.Client{Name: cr.Name, Kind: cr.Kind, Mappings: cr.Mappings, Client: cl}, nil
		},
		// Marrow's own resume, so queue_items.paused stays in step.
		Resume: func(ctx context.Context, id int64) error {
			return a.Engine.ControlQueueItem(ctx, id, engine.ActionResume)
		},
		Library: a.watchLibrary,
	}
	w.Start()
	a.OnClose(w.Close)
	return w
}

func (a *App) watchRow(ctx context.Context, id int64) (*watch.Row, error) {
	row := &watch.Row{ID: id, Season: -1, Episode: -1}
	var episodes string
	var paused int
	err := a.DB.QueryRowContext(ctx, `SELECT status, protocol, COALESCE(download_client_id, 0), client_item_id, output_path, paused, episode_ids FROM queue_items WHERE id = ?`, id).
		Scan(&row.Status, &row.Protocol, &row.ClientID, &row.ClientItemID, &row.OutputPath, &paused, &episodes)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	row.Paused = paused != 0
	var ids []int64
	_ = json.Unmarshal([]byte(episodes), &ids)
	row.Pack = len(ids) > 1
	if len(ids) == 1 {
		// A row for exactly one episode: that is the file to choose when
		// the caller names none.
		var s, e int
		if err := a.DB.QueryRowContext(ctx, `SELECT season_number, episode_number FROM episodes WHERE id = ?`, ids[0]).Scan(&s, &e); err == nil {
			row.Season, row.Episode = s, e
		}
	}
	return row, nil
}

// WatchLibraryFile finds the library file a queue row was imported as, or
// returns 0. Below zero, season and episode mean "whatever the row is for".
func (a *App) WatchLibraryFile(ctx context.Context, rowID int64, season, episode int) (fileID int64, key string, err error) {
	var item sql.NullInt64
	var episodes, status string
	if err := a.DB.QueryRowContext(ctx, `SELECT media_item_id, episode_ids, status FROM queue_items WHERE id = ?`, rowID).Scan(&item, &episodes, &status); err != nil || !item.Valid || status != "imported" {
		return 0, "", nil
	}
	var ids []int64
	_ = json.Unmarshal([]byte(episodes), &ids)
	where, args := "f.episode_id IS NULL", []any{item.Int64}
	switch {
	case season >= 0 && episode >= 0:
		where = "f.episode_id IN (SELECT id FROM episodes WHERE media_item_id = ? AND season_number = ? AND episode_number = ?)"
		args = append(args, item.Int64, season, episode)
	case len(ids) > 0:
		where = "f.episode_id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",") + ")"
		for _, id := range ids {
			args = append(args, id)
		}
	}
	err = a.DB.QueryRowContext(ctx, `SELECT f.id, f.storage_key FROM media_files f WHERE f.media_item_id = ? AND f.trashed_at IS NULL AND `+where+` ORDER BY f.size_bytes DESC LIMIT 1`, args...).Scan(&fileID, &key)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil
	}
	return fileID, key, err
}

// watchLibrary opens the file a queue row was imported as. The library
// may be on remote or encrypted storage, so it is read through Files.
func (a *App) watchLibrary(ctx context.Context, row *watch.Row, season, episode int) (*watch.LibraryFile, error) {
	fileID, key, err := a.WatchLibraryFile(ctx, row.ID, season, episode)
	if err != nil || fileID == 0 {
		return nil, err
	}
	_, size, r, done, err := a.Files.Open(ctx, fileID)
	if err != nil {
		return nil, err
	}
	return &watch.LibraryFile{Name: path.Base(strings.ReplaceAll(key, `\`, "/")), Size: size, R: r, Close: done}, nil
}
