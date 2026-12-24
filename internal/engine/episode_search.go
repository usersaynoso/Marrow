package engine

import (
	"context"
	"errors"

	"github.com/usersaynoso/marrow/internal/db"
)

// ErrNoEpisode means the episode asked for is not part of that series.
var ErrNoEpisode = errors.New("that episode is not in the library")

// SearchEpisode searches for one episode of a series, by its row id, and grabs
// the best single release. It is asked for by hand, so whether the episode is
// monitored does not matter. upgrades also looks for a better copy of an
// episode that is already here.
func (e *Engine) SearchEpisode(ctx context.Context, itemID, episodeID int64, upgrades bool) (*Outcome, error) {
	unlock := e.lockItem(itemID)
	defer unlock()
	out := &Outcome{Grabbed: []string{}, Warnings: []string{}}
	it, err := e.loadItem(ctx, itemID)
	if err != nil {
		return nil, err
	}
	p, err := e.preset(ctx, it)
	if err != nil {
		return nil, err
	}
	eps, err := e.loadEpisodes(ctx, itemID)
	if err != nil {
		return nil, err
	}
	var ep *episode
	for _, x := range eps {
		if x.ID == episodeID {
			ep = x
		}
	}
	switch {
	case ep == nil:
		return nil, ErrNoEpisode
	case ep.InQueue:
		out.Note = "already downloading"
		return out, nil
	case ep.Tier != nil && !upgrades:
		out.Note = "already in the library"
		return out, nil
	case ep.Tier == nil && ep.Status == "unreleased":
		out.Note = "not released yet"
		return out, nil
	}
	s, n := it.numbering(ep)
	results, warnings, err := e.searchAll(ctx, it.query(&s, &n))
	out.warn(warnings...)
	if err != nil {
		return out, err
	}
	out.Searched = 1
	_, _ = e.DB.ExecContext(ctx, `UPDATE episodes SET last_search_at = ? WHERE id = ?`, db.Now(), ep.ID)
	cands, err := e.evaluate(ctx, it, p, eps, map[int64]bool{ep.ID: true}, results, e.Config(ctx))
	if err != nil {
		return out, err
	}
	// Whole seasons are for a search of the series: this is for one episode.
	var usable []Candidate
	for _, c := range cands {
		if !c.Parsed.SeasonPack {
			usable = append(usable, c)
		}
	}
	if ok, err := e.grabBest(ctx, itemID, usable, out); err != nil || ok {
		return out, err
	}
	out.Note = noteFor(usable)
	return out, nil
}
