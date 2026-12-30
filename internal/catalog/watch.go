package catalog

// The watch state methods (spec sections 5.1 to 5.3).

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/api/codec"
	"github.com/ringmaster217/fractal/internal/events"
	"github.com/ringmaster217/fractal/internal/filter"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/operation"
	"github.com/ringmaster217/fractal/internal/store"
)

const (
	// playbackWindow is how long after an item is marked played a progress
	// report may still be on its way from before.
	playbackWindow = time.Minute
	// viewingLength is how long after an item is counted as played another
	// finish of it can only be another viewing.
	viewingLength = 6 * time.Hour

	maxWatchText = 200
	// maxBulk is the most items a bulk mark does while the caller waits.
	maxBulk = 5000
	// bulkBatch is how many items each transaction of a long bulk mark does.
	bulkBatch = 500
	// maxBatchUpdate is the most updates of one batchUpdate.
	maxBatchUpdate = 1000
)

// Device is where a progress report came from.
type Device struct{ ID, Name, ProfileID string }

// watcher is whose watch state a caller asks about: userID, seeing what both
// they and the caller may see. It is NOT_FOUND if there is no such user.
func watcher(ctx context.Context, q store.Querier, caller Viewer, userID string) (Viewer, error) {
	var libraries string
	err := q.QueryRowContext(ctx, "SELECT library_ids FROM users WHERE id = ?", userID).Scan(&libraries)
	if errors.Is(err, sql.ErrNoRows) {
		return Viewer{}, apierr.NotFound("user %q not found", userID)
	}
	if err != nil {
		return Viewer{}, err
	}
	out := Viewer{UserID: userID, LibraryIDs: caller.LibraryIDs}
	if userID == caller.UserID {
		return out, nil
	}
	theirs, err := parseList(libraries)
	if err != nil {
		return out, err
	}
	switch {
	case len(theirs) == 0:
	case len(caller.LibraryIDs) == 0:
		out.LibraryIDs = theirs
	default:
		both := slices.DeleteFunc(slices.Clone(caller.LibraryIDs), func(id string) bool { return !slices.Contains(theirs, id) })
		if len(both) == 0 {
			both = []string{""} // which no library is: empty would be all
		}
		out.LibraryIDs = both
	}
	return out, nil
}

// target is what a watch state is of.
type target struct {
	id        string
	kind      int // 0 for a show
	duration  int64
	libraryID string
}

func errStateNotFound(id string) error { return apierr.NotFound("watch state %q not found", id) }

// watchTarget is the item or show named, if the viewer may see it.
func watchTarget(ctx context.Context, q store.Querier, v Viewer, id string) (target, error) {
	t := target{id: id}
	where := filter.And(filter.SQL{Text: "s.id = ?", Args: []any{id}}, visibleShows(v))
	err := q.QueryRowContext(ctx, "SELECT s.library_id FROM tv_shows s WHERE "+where.Text, where.Args...).Scan(&t.libraryID)
	if !errors.Is(err, sql.ErrNoRows) {
		return t, err
	}
	where = filter.And(filter.SQL{Text: "i.id = ?", Args: []any{id}}, visibleItems(v))
	err = q.QueryRowContext(ctx, "SELECT i.kind, i.duration, i.library_id FROM items i WHERE "+where.Text, where.Args...).
		Scan(&t.kind, &t.duration, &t.libraryID)
	if errors.Is(err, sql.ErrNoRows) {
		return t, apierr.NotFound("item %q not found", id)
	}
	return t, err
}

func readWatch(ctx context.Context, q store.Querier, userID, id string) (*watchRow, error) {
	r, err := scanWatch(q.QueryRowContext(ctx, "SELECT "+watchColumns+" FROM "+watchTables+
		" WHERE w.user_id = ? AND (w.item_id = ? OR w.tv_show_id = ?)", userID, id, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // There is none.
	}
	return r, err
}

func newWatch(userID string, t target) *watchRow {
	return &watchRow{userID: userID, id: t.id, kind: t.kind, duration: t.duration, fresh: true}
}

func saveWatch(ctx context.Context, tx *sql.Tx, r *watchRow) error {
	item, show := any(r.id), any(nil)
	if r.kind == 0 {
		item, show = nil, r.id
	}
	// The two unique indexes are partial, so the row is replaced by hand.
	if err := exec(ctx, tx, "DELETE FROM watch_states WHERE user_id = ? AND (item_id = ? OR tv_show_id = ?)",
		r.userID, r.id, r.id); err != nil {
		return err
	}
	return exec(ctx, tx, `INSERT INTO watch_states (user_id, item_id, tv_show_id, position, played, counted, favorite, play_count,
		audio_language_code, subtitle_track_id, subtitles_enabled, last_profile_id, last_device_id, last_device_name,
		first_played_time, last_played_time, played_time, update_time)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.userID, item, show, r.position, r.played, r.counted, r.favorite, r.playCount, r.audio, r.subtitle, r.subtitles,
		r.profile, r.deviceID, r.deviceName, r.firstPlayed, r.lastPlayed, r.playedTime, r.update)
}

func (r *watchRow) touched(now int64) {
	if !r.firstPlayed.Valid {
		r.firstPlayed = sql.NullInt64{Int64: now, Valid: true}
	}
	r.lastPlayed = sql.NullInt64{Int64: now, Valid: true}
}

// markPlayed records that the item has been watched: it starts over next time,
// and a viewing is counted once.
func (r *watchRow) markPlayed(now int64) {
	if !r.played || !r.counted {
		r.playCount++
		r.playedTime = sql.NullInt64{Int64: now, Valid: true}
	}
	r.played, r.counted, r.position = true, true, 0
	r.touched(now)
}

func (r *watchRow) markUnplayed() {
	r.played, r.counted, r.position, r.playedTime = false, false, 0, sql.NullInt64{}
}

// report takes a position a player says it is at, against the user's
// thresholds.
func (r *watchRow) report(position, now int64, resume, played int32) {
	if r.duration > 0 {
		position = min(position, r.duration)
	}
	if r.playedTime.Valid && now-r.playedTime.Int64 > viewingLength.Microseconds() {
		r.counted = false
	}
	switch {
	case r.duration > 0 && position*100 >= int64(played)*r.duration:
		r.markPlayed(now)
		return
	case r.duration > 0 && position*100 < int64(resume)*r.duration:
		r.position, r.counted = 0, false // at the start again
	default:
		r.position = position
	}
	r.touched(now)
}

// thresholds are the user's: below resume there is nothing to resume, from
// played on an item has been watched.
func thresholds(ctx context.Context, q store.Querier, userID string) (resume, played int32, err error) {
	var stored string
	if err := q.QueryRowContext(ctx, "SELECT preferences FROM users WHERE id = ?", userID).Scan(&stored); err != nil {
		return 0, 0, err
	}
	p := &fractalv1.UserPreferences{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(stored), p); err != nil {
		return 0, 0, err
	}
	if p.PlayedThresholdPercent == 0 {
		return 2, 90, nil // never set
	}
	return p.ResumeThresholdPercent, p.PlayedThresholdPercent, nil
}

// WatchUpdate is one UpdateWatchState.
type WatchUpdate struct {
	ID           string
	State        *fractalv1.WatchState
	Mask         *fieldmaskpb.FieldMask
	AllowMissing bool
	From         Device
}

// updateState changes a state by an update.
func (s *Service) updateState(ctx context.Context, tx *sql.Tx, v Viewer, u WatchUpdate) (*watchRow, target, error) {
	t, err := watchTarget(ctx, tx, v, u.ID)
	if err != nil {
		return nil, t, err
	}
	r, err := readWatch(ctx, tx, v.UserID, u.ID)
	if err != nil {
		return nil, t, err
	}
	if r == nil {
		if !u.AllowMissing {
			return nil, t, errStateNotFound(u.ID)
		}
		r = newWatch(v.UserID, t)
	}
	in := u.State
	if in == nil {
		return nil, t, apierr.InvalidField("watchState", "is required")
	}
	named := map[string]struct {
		id   string
		kind int
	}{"movieId": {in.GetMovieId(), kindMovie}, "episodeId": {in.GetEpisodeId(), kindEpisode}, "tvShowId": {in.GetTvShowId(), 0}}
	for field, n := range named {
		if n.id != "" && (n.id != t.id || n.kind != t.kind) {
			return nil, t, apierr.InvalidField("watchState."+field, "does not match the watch state %q", t.id)
		}
	}
	next := r.message()
	applied, err := codec.ApplyUpdate(next, in, u.Mask)
	if err != nil {
		return nil, t, err
	}
	writes := func(path string) bool { return slices.Contains(applied, path) }
	if t.kind == 0 {
		for _, path := range applied {
			if path != "favorite" && path != "tv_show_id" {
				return nil, t, apierr.InvalidField("updateMask", "only favorite can be set on a show")
			}
		}
	}
	switch {
	case writes("position") && next.Position.AsDuration() < 0:
		return nil, t, apierr.InvalidField("watchState.position", "must not be negative")
	case writes("play_count") && next.PlayCount < 0:
		return nil, t, apierr.InvalidField("watchState.playCount", "must not be negative")
	case writes("audio_language_code") && len(next.AudioLanguageCode) > maxWatchText:
		return nil, t, apierr.InvalidField("watchState.audioLanguageCode", "is too long")
	case writes("subtitle_track_id") && len(next.SubtitleTrackId) > maxWatchText:
		return nil, t, apierr.InvalidField("watchState.subtitleTrackId", "is too long")
	}

	now := s.now().UnixMicro()
	// A progress report sent before the item was marked played may arrive after:
	// it is stale.
	progress := writes("position")
	stale := progress && r.played && r.playedTime.Valid && now-r.playedTime.Int64 < playbackWindow.Microseconds()
	if writes("favorite") {
		r.favorite = next.Favorite
	}
	if writes("audio_language_code") {
		r.audio = next.AudioLanguageCode
	}
	if writes("subtitle_track_id") {
		r.subtitle = next.SubtitleTrackId
	}
	if writes("subtitles_enabled") {
		r.subtitles = next.SubtitlesEnabled
	}
	mark := false
	if writes("played") {
		switch {
		case next.Played:
			r.markPlayed(now)
			mark = true
		case !stale:
			r.markUnplayed()
		}
	}
	if progress && !mark && !stale {
		resume, played, err := thresholds(ctx, tx, v.UserID)
		if err != nil {
			return nil, t, err
		}
		r.report(next.Position.AsDuration().Microseconds(), now, resume, played)
	}
	if progress && u.From != (Device{}) {
		r.deviceID, r.deviceName = u.From.ID, u.From.Name
		if u.From.ProfileID != "" {
			r.profile = u.From.ProfileID
		}
	}
	if writes("play_count") {
		r.playCount = max(r.playCount, next.PlayCount) // never down
	}
	r.update = now
	return r, t, saveWatch(ctx, tx, r)
}

// stateChange is a state that was written or removed, to announce.
type stateChange struct {
	state     *fractalv1.WatchState
	libraryID string
	typ       fractalv1.Event_Type
}

func changed(r *watchRow, libraryID string) stateChange {
	typ := fractalv1.Event_RESOURCE_UPDATED
	if r.fresh {
		typ = fractalv1.Event_RESOURCE_CREATED
	}
	return stateChange{state: r.message(), libraryID: libraryID, typ: typ}
}

func (s *Service) announceStates(changes []stateChange) {
	for _, c := range changes {
		topics := []string{events.WatchStatesTopic(c.state.UserId)}
		if c.typ == fractalv1.Event_RESOURCE_DELETED {
			s.publish(topics, c.typ, "WatchState", c.state.Id, c.libraryID, &fractalv1.ResourceDeletedPayload{Id: c.state.Id})
			continue
		}
		s.publish(topics, c.typ, "WatchState", c.state.Id, c.libraryID, c.state)
	}
}

// withSummaries adds what each state is of.
func withSummaries(ctx context.Context, q store.Querier, states []*fractalv1.WatchState) error {
	ids := make([]string, len(states))
	for i, w := range states {
		ids[i] = w.Id
	}
	summaries, err := Summaries(ctx, q, ids)
	if err != nil {
		return err
	}
	for _, w := range states {
		w.ItemSummary = summaries[w.Id]
	}
	return nil
}

// writeStates runs fn, which changes states, in one transaction, and announces
// what it changed.
func (s *Service) writeStates(ctx context.Context, fn func(*sql.Tx) ([]stateChange, error)) ([]*fractalv1.WatchState, error) {
	var changes []stateChange
	var out []*fractalv1.WatchState
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		if changes, err = fn(tx); err != nil {
			return err
		}
		out = make([]*fractalv1.WatchState, len(changes))
		for i, c := range changes {
			out[i] = c.state
		}
		return withSummaries(ctx, tx, out)
	})
	if err != nil {
		return nil, internal(err)
	}
	s.announceStates(changes)
	return out, nil
}

// GetWatchState returns a user's state of an item or show, or NOT_FOUND.
func (s *Service) GetWatchState(ctx context.Context, caller Viewer, userID, id string) (*fractalv1.WatchState, error) {
	return read(ctx, s, func(tx *sql.Tx) (*fractalv1.WatchState, error) {
		v, err := watcher(ctx, tx, caller, userID)
		if err != nil {
			return nil, err
		}
		if _, err := watchTarget(ctx, tx, v, id); err != nil {
			return nil, err
		}
		r, err := readWatch(ctx, tx, userID, id)
		if err != nil {
			return nil, err
		}
		if r == nil {
			return nil, errStateNotFound(id)
		}
		out := r.message()
		return out, withSummaries(ctx, tx, []*fractalv1.WatchState{out})
	})
}

// UpdateWatchStates applies updates, all of them or none.
func (s *Service) UpdateWatchStates(ctx context.Context, caller Viewer, userID string, updates []WatchUpdate,
) ([]*fractalv1.WatchState, error) {
	if len(updates) == 0 || len(updates) > maxBatchUpdate {
		return nil, apierr.InvalidField("requests", "must hold 1 to %d updates", maxBatchUpdate)
	}
	return s.writeStates(ctx, func(tx *sql.Tx) ([]stateChange, error) {
		v, err := watcher(ctx, tx, caller, userID)
		if err != nil {
			return nil, err
		}
		changes := make([]stateChange, len(updates))
		for i, u := range updates {
			r, t, err := s.updateState(ctx, tx, v, u)
			if err != nil {
				return nil, err
			}
			changes[i] = changed(r, t.libraryID)
		}
		return changes, nil
	})
}

// DeleteWatchState forgets a user's state of an item or show.
func (s *Service) DeleteWatchState(ctx context.Context, caller Viewer, userID, id string) error {
	_, err := s.writeStates(ctx, func(tx *sql.Tx) ([]stateChange, error) {
		v, err := watcher(ctx, tx, caller, userID)
		if err != nil {
			return nil, err
		}
		t, err := watchTarget(ctx, tx, v, id)
		if err != nil {
			return nil, err
		}
		r, err := readWatch(ctx, tx, userID, id)
		if err != nil {
			return nil, err
		}
		if r == nil {
			return nil, errStateNotFound(id)
		}
		if err := exec(ctx, tx, "DELETE FROM watch_states WHERE user_id = ? AND (item_id = ? OR tv_show_id = ?)",
			userID, id, id); err != nil {
			return nil, err
		}
		return []stateChange{{state: r.message(), libraryID: t.libraryID, typ: fractalv1.Event_RESOURCE_DELETED}}, nil
	})
	return err
}

// mark marks one item played or unplayed. changed is false if it was already.
func mark(r *watchRow, played bool, now int64) (changed bool) {
	switch {
	case played && r.played && r.position == 0:
		return false
	case !played && !r.played && r.position == 0:
		return false
	case played && r.played:
		r.position, r.counted = 0, true
	case played:
		r.markPlayed(now)
	default:
		r.markUnplayed()
	}
	r.update = now
	return true
}

// MarkWatchState marks an item played or unplayed. A show cannot be marked:
// mark its episodes.
func (s *Service) MarkWatchState(ctx context.Context, caller Viewer, userID, id string, played bool,
) (*fractalv1.WatchState, error) {
	out, err := s.writeStates(ctx, func(tx *sql.Tx) ([]stateChange, error) {
		v, err := watcher(ctx, tx, caller, userID)
		if err != nil {
			return nil, err
		}
		t, err := watchTarget(ctx, tx, v, id)
		if err != nil {
			return nil, err
		}
		if t.kind == 0 {
			return nil, apierr.InvalidArgument("a show cannot be marked: mark its episodes with tvShowId")
		}
		r, err := readWatch(ctx, tx, userID, id)
		if err != nil {
			return nil, err
		}
		fresh := r == nil
		if fresh {
			r = newWatch(userID, t)
		}
		now := s.now().UnixMicro()
		if mark(r, played, now) || fresh {
			r.update = now
			if err := saveWatch(ctx, tx, r); err != nil {
				return nil, err
			}
		}
		return []stateChange{changed(r, t.libraryID)}, nil
	})
	if err != nil {
		return nil, err
	}
	return out[0], nil
}

// The schemas of the filter of a bulk mark: the fields of an episode or of a
// movie, under that name.
var (
	bulkEpisodes = prefixed("episode.", EpisodeListSchema)
	bulkMovies   = prefixed("movie.", MovieListSchema)
)

func prefixed(prefix string, schema *filter.Schema) *filter.Schema {
	out := &filter.Schema{Fields: map[string]filter.Field{}, Key: schema.Key}
	for name, f := range schema.Fields {
		out.Fields[prefix+name] = f
	}
	return out
}

// bulkScope is the items a bulk mark is of.
func bulkScope(ctx context.Context, q store.Querier, v Viewer, req *fractalv1.BatchMarkPlayedRequest) ([]string, error) {
	scopes := 0
	for _, set := range []bool{req.TvShowId != "", len(req.ItemIds) > 0, req.Filter != ""} {
		if set {
			scopes++
		}
	}
	switch {
	case scopes != 1:
		return nil, apierr.InvalidArgument("exactly one of tvShowId, itemIds and filter must be set")
	case req.SeasonNumber != nil && req.TvShowId == "":
		return nil, apierr.InvalidField("seasonNumber", "goes with tvShowId")
	}
	switch {
	case req.TvShowId != "":
		if _, err := show(ctx, q, Viewer{LibraryIDs: v.LibraryIDs}, fractalv1.CatalogView_BASIC, req.TvShowId); err != nil {
			return nil, err
		}
		var seasons []int32
		if req.SeasonNumber != nil {
			seasons = []int32{*req.SeasonNumber}
		}
		ids, err := EpisodeIDs(ctx, q, v, req.TvShowId, "", seasons, "")
		if err == nil && len(ids) == 0 {
			err = apierr.NotFound("season %d not found", req.GetSeasonNumber())
		}
		return ids, err

	case len(req.ItemIds) > 0:
		ids := slices.Compact(slices.Sorted(slices.Values(req.ItemIds)))
		where := filter.And(filter.SQL{Text: "i.id IN (SELECT value FROM json_each(?))", Args: []any{jsonList(ids)}}, visibleItems(v))
		found, err := collect(ctx, q, "SELECT i.id FROM items i WHERE "+where.Text, where.Args, scanID)
		if err != nil {
			return nil, err
		}
		if len(found) != len(ids) {
			for _, id := range ids {
				if !slices.Contains(found, id) {
					return nil, apierr.NotFound("item %q not found", id)
				}
			}
		}
		return ids, nil
	}
	from, key := episodeFrom(v), "e.id"
	cond, err := bulkEpisodes.Filter(req.Filter)
	if err != nil {
		movies, movieErr := bulkMovies.Filter(req.Filter)
		if movieErr != nil {
			return nil, err
		}
		from, key, cond = movieFrom(v), "m.id", movies
	}
	where := filter.And(visibleItems(v), cond)
	return collect(ctx, q, "SELECT "+key+" FROM "+from.Text+" WHERE "+where.Text+" ORDER BY "+key,
		slices.Concat(from.Args, where.Args), scanID)
}

// maxReported is the most IDs a bulk mark names.
const maxReported = 100

// markMany marks items in one transaction and adds to out what it did.
func (s *Service) markMany(ctx context.Context, userID string, ids []string, played bool,
	out *fractalv1.BatchMarkPlayedResponse,
) error {
	var (
		changes   []stateChange
		unchanged int32
	)
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		changes, unchanged = nil, 0
		list := jsonList(ids)
		type item struct {
			id, library string
			kind        int
			duration    int64
		}
		items, err := collect(ctx, tx, "SELECT id, library_id, kind, duration FROM items WHERE id IN (SELECT value FROM json_each(?))",
			[]any{list}, func(sc store.Scanner) (i item, err error) {
				return i, sc.Scan(&i.id, &i.library, &i.kind, &i.duration)
			})
		if err != nil {
			return err
		}
		states, err := watchStates(ctx, tx, Viewer{UserID: userID}, ids)
		if err != nil {
			return err
		}
		now := s.now().UnixMicro()
		for _, i := range items {
			r := states[i.id]
			if r == nil {
				r = newWatch(userID, target{id: i.id, kind: i.kind, duration: i.duration})
			}
			if !mark(r, played, now) {
				unchanged++
				continue
			}
			if err := saveWatch(ctx, tx, r); err != nil {
				return err
			}
			changes = append(changes, changed(r, i.library))
		}
		return nil
	})
	if err != nil {
		return internal(err)
	}
	out.UnchangedCount += unchanged
	out.MarkedCount += int32(len(changes)) //nolint:gosec // At most a batch.
	for _, c := range changes {
		if len(out.ItemIds) < maxReported {
			out.ItemIds = append(out.ItemIds, c.state.Id)
		}
	}
	s.announceStates(changes)
	return nil
}

// BulkMarkWatchStates marks the items of a scope played or unplayed: at once,
// or for more than maxBulk as an operation of owner's.
func (s *Service) BulkMarkWatchStates(ctx context.Context, caller Viewer, owner, userID string,
	req *fractalv1.BatchMarkPlayedRequest, played bool,
) (proto.Message, error) {
	ids, err := read(ctx, s, func(tx *sql.Tx) ([]string, error) {
		v, err := watcher(ctx, tx, caller, userID)
		if err != nil {
			return nil, err
		}
		return bulkScope(ctx, tx, v, req)
	})
	if err != nil {
		return nil, err
	}
	if len(ids) <= s.maxBulk() {
		out := &fractalv1.BatchMarkPlayedResponse{}
		if err := s.markMany(ctx, userID, ids, played, out); err != nil {
			return nil, err
		}
		return out, nil
	}
	total := int32(len(ids)) //nolint:gosec // As many items as there are.
	return operation.Start(ctx, s.ops, owner, &fractalv1.BatchMarkPlayedMetadata{TotalCount: total},
		func(ctx context.Context, op *operation.Op[*fractalv1.BatchMarkPlayedMetadata]) (*fractalv1.BatchMarkPlayedResponse, error) {
			out := &fractalv1.BatchMarkPlayedResponse{}
			for part := range slices.Chunk(ids, bulkBatch) {
				if err := ctx.Err(); err != nil {
					return out, err
				}
				if err := s.markMany(ctx, userID, part, played, out); err != nil {
					return out, fmt.Errorf("marking: %w", err)
				}
				op.Update(func(m *fractalv1.BatchMarkPlayedMetadata) { m.ProcessedCount += int32(len(part)) }) //nolint:gosec // At most a batch.
			}
			return out, nil
		})
}

// maxBulk is the most items marked while the caller waits.
func (s *Service) maxBulk() int {
	if s.bulkLimit > 0 {
		return s.bulkLimit
	}
	return maxBulk
}

// WatchStateListSchema is what ListWatchStates filters and sorts by.
var WatchStateListSchema = &filter.Schema{
	Fields: map[string]filter.Field{
		"movieId":        {Column: "(CASE WHEN i.kind = 1 THEN w.item_id ELSE '' END)", Type: filter.String},
		"episodeId":      {Column: "(CASE WHEN i.kind = 2 THEN w.item_id ELSE '' END)", Type: filter.String},
		"tvShowId":       {Column: "coalesce(w.tv_show_id, '')", Type: filter.String},
		"played":         {Column: "w.played", Type: filter.Bool, NotNull: true},
		"favorite":       {Column: "w.favorite", Type: filter.Bool, NotNull: true},
		"playCount":      {Column: "w.play_count", Type: filter.Int, Sortable: true, NotNull: true},
		"lastPlayedTime": {Column: "w.last_played_time", Type: filter.Timestamp, Sortable: true},
		"playedTime":     {Column: "w.played_time", Type: filter.Timestamp, Sortable: true},
		"updateTime":     {Column: "w.update_time", Type: filter.Timestamp, Sortable: true, NotNull: true},
	},
	Key:          []string{"coalesce(w.item_id, w.tv_show_id)"},
	DefaultOrder: "updateTime desc",
}

// ListWatchStates returns a page of a user's states.
func (s *Service) ListWatchStates(ctx context.Context, caller Viewer, userID string, in ListQuery) (
	rows []*fractalv1.WatchState, next *filter.Cursor, total int, err error,
) {
	err = s.db.Read(ctx, func(tx *sql.Tx) error {
		v, err := watcher(ctx, tx, caller, userID)
		if err != nil {
			return err
		}
		visible := filter.SQL{
			Text: `w.user_id = ? AND (w.item_id IS NOT NULL AND i.missing_since IS NULL OR w.tv_show_id IS NOT NULL AND
				EXISTS (SELECT 1 FROM episodes e JOIN items o ON o.id = e.id WHERE e.tv_show_id = w.tv_show_id AND o.missing_since IS NULL))`,
			Args: []any{userID},
		}
		libraries := v.Libraries("coalesce(i.library_id, (SELECT library_id FROM tv_shows WHERE id = w.tv_show_id))")
		var found []*watchRow
		found, next, total, err = listPage(ctx, tx, store.Query{
			Select: filter.SQL{Text: watchColumns}, From: filter.SQL{Text: watchTables},
			Where: []filter.SQL{visible, libraries, in.Filter}, Order: in.Order,
		}, in.After, in.Size, scanWatch)
		if err != nil {
			return err
		}
		rows = make([]*fractalv1.WatchState, len(found))
		for i, r := range found {
			rows[i] = r.message()
		}
		return withSummaries(ctx, tx, rows)
	})
	if err != nil {
		return nil, nil, 0, internal(err)
	}
	return rows, next, total, nil
}
