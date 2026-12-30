package catalog

// Continue watching (spec section 5.5).

import (
	"cmp"
	"context"
	"database/sql"
	"slices"
	"strings"

	"github.com/ringmaster217/fractal/internal/catalog/images"
	"github.com/ringmaster217/fractal/internal/filter"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

// offer is something to continue with.
type offer struct {
	id, showID string
	reason     fractalv1.ContinueWatchingItem_Reason
	lastPlayed int64
}

// offers are what the viewer has under way: films with a resume point, and of
// each show they are watching the one episode to play next.
func offers(ctx context.Context, q store.Querier, v Viewer) ([]offer, error) {
	where := filter.And(filter.SQL{Text: "w.user_id = ? AND w.position > 0 AND i.kind = 1", Args: []any{v.UserID}}, visibleItems(v))
	out, err := collect(ctx, q, "SELECT w.item_id, coalesce(w.last_played_time, 0) FROM watch_states w JOIN items i ON i.id = w.item_id WHERE "+
		where.Text, where.Args, func(sc store.Scanner) (o offer, err error) {
		o.reason = fractalv1.ContinueWatchingItem_IN_PROGRESS
		return o, sc.Scan(&o.id, &o.lastPlayed)
	})
	if err != nil {
		return nil, err
	}
	where = filter.And(filter.SQL{Text: "w.user_id = ? AND (w.position > 0 OR w.played = 1)", Args: []any{v.UserID}}, visibleItems(v))
	shows, err := collect(ctx, q, `SELECT DISTINCT e.tv_show_id FROM watch_states w JOIN items i ON i.id = w.item_id
		JOIN episodes e ON e.id = i.id WHERE `+where.Text, where.Args, scanID)
	if err != nil {
		return nil, err
	}
	progress, err := showProgress(ctx, q, v, shows)
	if err != nil {
		return nil, err
	}
	for _, id := range shows {
		episodes := progress[id]
		next, ok := nextUp(episodes)
		if !ok {
			continue // watched to the end
		}
		o := offer{id: next.id, showID: id, reason: fractalv1.ContinueWatchingItem_NEXT_UP}
		if next.started() {
			o.reason = fractalv1.ContinueWatchingItem_IN_PROGRESS
		}
		for _, e := range episodes {
			o.lastPlayed = max(o.lastPlayed, e.lastPlayed)
		}
		out = append(out, o)
	}
	slices.SortFunc(out, func(a, b offer) int {
		return cmp.Or(cmp.Compare(b.lastPlayed, a.lastPlayed), strings.Compare(a.id, b.id))
	})
	return out, nil
}

// ContinueWatching returns up to size of what a user has under way, the most
// recently played first, skipping the first offset. total is how many there
// are.
func (s *Service) ContinueWatching(ctx context.Context, caller Viewer, userID string, offset, size int) (
	rows []*fractalv1.ContinueWatchingItem, total int, err error,
) {
	err = s.db.Read(ctx, func(tx *sql.Tx) error {
		v, err := watcher(ctx, tx, caller, userID)
		if err != nil {
			return err
		}
		all, err := offers(ctx, tx, v)
		if err != nil {
			return err
		}
		total = len(all)
		all = all[min(max(offset, 0), total):]
		all = all[:min(size, len(all))]
		rows, err = describeOffers(ctx, tx, v, all)
		return err
	})
	if err != nil {
		return nil, 0, internal(err)
	}
	return rows, total, nil
}

func describeOffers(ctx context.Context, q store.Querier, v Viewer, list []offer) ([]*fractalv1.ContinueWatchingItem, error) {
	ids := make([]string, 0, len(list))
	owners := make([]string, 0, 2*len(list))
	for _, o := range list {
		ids = append(ids, o.id)
		owners = append(owners, o.id)
		if o.showID != "" {
			owners = append(owners, o.showID)
		}
	}
	summaries, err := Summaries(ctx, q, ids)
	if err != nil {
		return nil, err
	}
	states, err := watchStates(ctx, q, v, ids)
	if err != nil {
		return nil, err
	}
	sets, err := images.Load(ctx, q, owners, false)
	if err != nil {
		return nil, err
	}
	out := make([]*fractalv1.ContinueWatchingItem, 0, len(list))
	for _, o := range list {
		summary := summaries[o.id]
		kind := kindMovie
		item := &fractalv1.ContinueWatchingItem{
			Reason: o.reason, ItemType: summary.GetItemType(), Title: summary.GetTitle(), Subtitle: summary.GetSubtitle(),
			TvShowId: o.showID, Images: sets[o.id],
		}
		if o.showID == "" {
			item.Item = &fractalv1.ContinueWatchingItem_MovieId{MovieId: o.id}
		} else {
			kind = kindEpisode
			item.Item = &fractalv1.ContinueWatchingItem_EpisodeId{EpisodeId: o.id}
			// An episode has a still; the show has the rest.
			if item.Images == nil {
				item.Images = &fractalv1.ImageSet{}
			}
			of := sets[o.showID]
			item.Images.Poster = cmp.Or(item.Images.Poster, of.GetPoster())
			item.Images.Backdrop = cmp.Or(item.Images.Backdrop, of.GetBackdrop())
			item.Images.Logo = cmp.Or(item.Images.Logo, of.GetLogo())
		}
		item.WatchState = itemState(v, states, o.id, kind, summary.GetDuration())
		out = append(out, item)
	}
	return out, nil
}
