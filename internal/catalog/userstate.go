package catalog

// The viewer's watch state as catalog reads carry it (spec section 5.4), and
// which episode comes next.

import (
	"context"
	"database/sql"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

// wantsState reports whether a read is to say what its viewer has watched.
func (v Viewer) wantsState() bool { return v.UserID != "" && !v.NoUserState }

// watchRow is a row of watch_states, with what its item says of it.
type watchRow struct {
	userID, id string
	kind       int   // of the item; 0 for a show
	duration   int64 // microseconds

	position                            int64
	played, counted, favorite           bool
	playCount                           int32
	audio, subtitle                     string
	subtitles                           bool
	profile, deviceID, deviceName       string
	firstPlayed, lastPlayed, playedTime sql.NullInt64
	update                              int64
	// fresh says that there was none until now.
	fresh bool
}

const watchColumns = `w.user_id, coalesce(w.item_id, w.tv_show_id), coalesce(i.kind, 0), coalesce(i.duration, 0), w.position,
	w.played, w.counted, w.favorite, w.play_count, w.audio_language_code, w.subtitle_track_id, w.subtitles_enabled,
	w.last_profile_id, w.last_device_id, w.last_device_name, w.first_played_time, w.last_played_time, w.played_time, w.update_time`

const watchTables = "watch_states w LEFT JOIN items i ON i.id = w.item_id"

func scanWatch(sc store.Scanner) (*watchRow, error) {
	var r watchRow
	err := sc.Scan(&r.userID, &r.id, &r.kind, &r.duration, &r.position, &r.played, &r.counted, &r.favorite, &r.playCount, &r.audio,
		&r.subtitle, &r.subtitles, &r.profile, &r.deviceID, &r.deviceName, &r.firstPlayed, &r.lastPlayed, &r.playedTime, &r.update)
	return &r, err
}

func (r *watchRow) message() *fractalv1.WatchState {
	out := &fractalv1.WatchState{
		Id: r.id, UserId: r.userID, Played: r.played, PlayCount: r.playCount, Favorite: r.favorite,
		AudioLanguageCode: r.audio, SubtitleTrackId: r.subtitle, SubtitlesEnabled: r.subtitles,
		LastProfileId: r.profile, LastDeviceId: r.deviceID, LastDeviceName: r.deviceName,
		Position: durationpb.New(time.Duration(r.position) * time.Microsecond),
	}
	switch r.kind {
	case kindMovie:
		out.Item = &fractalv1.WatchState_MovieId{MovieId: r.id}
	case kindEpisode:
		out.Item = &fractalv1.WatchState_EpisodeId{EpisodeId: r.id}
	default:
		out.Item = &fractalv1.WatchState_TvShowId{TvShowId: r.id}
		out.Position = nil
	}
	if r.duration > 0 {
		out.Duration = durationpb.New(time.Duration(r.duration) * time.Microsecond)
		out.PercentComplete = int32(min(r.position*100/r.duration, 100)) //nolint:gosec // At most 100.
	}
	if r.firstPlayed.Valid {
		out.FirstPlayedTime = timestamp(r.firstPlayed.Int64)
	}
	if r.lastPlayed.Valid {
		out.LastPlayedTime = timestamp(r.lastPlayed.Int64)
	}
	if r.playedTime.Valid {
		out.PlayedTime = timestamp(r.playedTime.Int64)
	}
	if r.update > 0 {
		out.UpdateTime = timestamp(r.update)
	}
	return out
}

// watchStates are the viewer's states of the items or shows named, by ID.
func watchStates(ctx context.Context, q store.Querier, v Viewer, ids []string) (map[string]*watchRow, error) {
	list := jsonList(ids)
	rows, err := collect(ctx, q, "SELECT "+watchColumns+" FROM "+watchTables+` WHERE w.user_id = ?
		AND (w.item_id IN (SELECT value FROM json_each(?)) OR w.tv_show_id IN (SELECT value FROM json_each(?)))`,
		[]any{v.UserID, list, list}, scanWatch)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*watchRow, len(rows))
	for _, r := range rows {
		out[r.id] = r
	}
	return out, nil
}

// itemState is what a catalog read says of an item: its state, or that nothing
// has been watched of it.
func itemState(v Viewer, states map[string]*watchRow, id string, kind int, duration *durationpb.Duration) *fractalv1.WatchState {
	r := states[id]
	if r == nil {
		r = &watchRow{userID: v.UserID, id: id, kind: kind, duration: duration.AsDuration().Microseconds()}
	}
	return r.message()
}

// progress is what is known of an episode when choosing the next one.
type progress struct {
	id                     string
	showID                 string
	season, episode        int32
	played                 bool
	position               int64
	lastPlayed, updateTime int64
}

func (p progress) started() bool { return p.position > 0 }

// nextUp chooses the episode to play next of those of a show or a season, which
// are in order: one that is under way, the latest if several; otherwise the
// first unplayed one after the last played. Specials are passed over unless the
// episode watched last was one. ok is false when there is nothing to offer.
func nextUp(episodes []progress) (next progress, ok bool) {
	for _, e := range episodes {
		if e.started() && (!ok || e.lastPlayed > next.lastPlayed) {
			next, ok = e, true
		}
	}
	if ok {
		return next, true
	}
	var last *progress
	for i, e := range episodes {
		if e.played && (last == nil || e.lastPlayed > last.lastPlayed) {
			last = &episodes[i]
		}
	}
	after := func(special bool) (progress, bool) {
		var out progress
		found := false
		for _, e := range episodes {
			switch {
			case (e.season == 0) != special:
			case e.played:
				found = false // what came before is behind
			case !found:
				out, found = e, true
			}
		}
		return out, found
	}
	if last != nil && last.season == 0 {
		if next, ok = after(true); ok {
			return next, true
		}
	}
	return after(false)
}

const progressColumns = `e.id, e.tv_show_id, e.season_number, e.episode_number, coalesce(w.played, 0), coalesce(w.position, 0),
	coalesce(w.last_played_time, 0), coalesce(w.update_time, 0)`

// showProgress is the viewer's progress through the episodes there are of the
// shows, in order.
func showProgress(ctx context.Context, q store.Querier, v Viewer, showIDs []string) (map[string][]progress, error) {
	rows, err := collect(ctx, q, "SELECT "+progressColumns+` FROM episodes e JOIN items i ON i.id = e.id
		LEFT JOIN watch_states w ON w.item_id = e.id AND w.user_id = ?
		WHERE i.missing_since IS NULL AND e.tv_show_id IN (SELECT value FROM json_each(?))
		ORDER BY e.tv_show_id, e.season_number, e.episode_number, e.id`, []any{v.UserID, jsonList(showIDs)},
		func(sc store.Scanner) (p progress, err error) {
			return p, sc.Scan(&p.id, &p.showID, &p.season, &p.episode, &p.played, &p.position, &p.lastPlayed, &p.updateTime)
		})
	if err != nil {
		return nil, err
	}
	out := map[string][]progress{}
	for _, p := range rows {
		out[p.showID] = append(out[p.showID], p)
	}
	return out, nil
}

// seriesState sums up the progress through episodes, which are in order.
func seriesState(episodes []progress) *fractalv1.SeriesUserState {
	out := &fractalv1.SeriesUserState{}
	var last int64
	for _, e := range episodes {
		if e.played {
			out.WatchedEpisodeCount++
		} else {
			out.UnwatchedEpisodeCount++
		}
		last = max(last, e.lastPlayed)
	}
	if next, ok := nextUp(episodes); ok {
		out.NextUpEpisodeId, out.NextUpSeasonNumber, out.NextUpEpisodeNumber = next.id, next.season, next.episode
	}
	if last > 0 {
		out.LastPlayedTime = timestamp(last)
	}
	return out
}
