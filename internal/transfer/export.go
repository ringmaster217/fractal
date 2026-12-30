package transfer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/catalog"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

func (s *Service) runExport(ctx context.Context, id, subject string) (*fractalv1.Export, error) {
	e, err := readExport(ctx, s.db.Reader(), id)
	if err != nil {
		return nil, err
	}
	part := s.archive(id) + ".part"
	err = func() error {
		if err := os.MkdirAll(s.dir(), 0o700); err != nil {
			return err
		}
		w, err := newWriter(part, s.now())
		if err != nil {
			return err
		}
		if err := s.write(ctx, w, e, subject); err != nil {
			_, _, _ = w.close()
			return err
		}
		size, sum, err := w.close()
		if err != nil {
			return err
		}
		if err := os.Rename(part, s.archive(id)); err != nil {
			return err
		}
		now := s.now()
		e.State, e.SizeBytes, e.Sha256, e.RecordCounts = fractalv1.Export_SUCCEEDED, size, sum, w.counts
		e.CompleteTime, e.ExpireTime = timestamppb.New(now), timestamppb.New(now.Add(lifetime))
		return s.changeExport(ctx, id, func(cur *fractalv1.Export) { overwrite(cur, e) })
	}()
	if err != nil {
		status := failureOf(err)
		serr := s.changeExport(ctx, id, func(cur *fractalv1.Export) {
			cur.State, cur.Error = fractalv1.Export_FAILED, status
		})
		var gone *apierr.Error
		if errors.As(serr, &gone) {
			serr = nil // deleted meanwhile
		}
		return nil, errors.Join(err, serr, removeFiles(part, s.archive(id)))
	}
	return e, nil
}

// failureOf is what a resource records of an error.
func failureOf(err error) *statuspb.Status {
	e := apierr.From(err)
	return &statuspb.Status{Code: int32(e.Code), Message: e.Message}
}

// references collects the items and shows that records name.
type references struct{ items, shows map[string]bool }

// messages writes one message on each line.
func messages[T proto.Message](w *writer, name string, list []T) error {
	lines := make([]rawMessage, len(list))
	for i, m := range list {
		b, err := protojson.Marshal(m)
		if err != nil {
			return err
		}
		lines[i] = b
	}
	return records(w, name, lines)
}

// rawMessage is JSON that is already encoded.
type rawMessage []byte

func (m rawMessage) MarshalJSON() ([]byte, error) { return m, nil }

// each reads the resources that the IDs a query finds name.
func each[T any](ctx context.Context, s *Service, query string, get func(id string) (T, error)) ([]T, error) {
	ids, err := s.ids(ctx, query)
	if err != nil {
		return nil, err
	}
	out := make([]T, 0, len(ids))
	for _, id := range ids {
		v, err := get(id)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// write puts the records of the export's scopes into the archive.
func (s *Service) write(ctx context.Context, w *writer, e *fractalv1.Export, subject string) error {
	has := func(scope fractalv1.Export_Scope) bool { return slices.Contains(e.Scopes, scope) }
	if err := s.writeConfig(ctx, w, e, has); err != nil {
		return err
	}
	refs := references{map[string]bool{}, map[string]bool{}}
	// One snapshot, so that the records agree with each other.
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		for _, part := range []struct {
			scope fractalv1.Export_Scope
			write func() error
		}{
			{fractalv1.Export_USERS, func() error { return writeUsers(ctx, tx, w, e) }},
			{fractalv1.Export_WORKER_CONFIG, func() error { return writeWorkers(ctx, tx, w, e.IncludeCredentials) }},
			{fractalv1.Export_WATCH_STATES, func() error { return writeWatchStates(ctx, tx, w, e, subject, refs) }},
			{fractalv1.Export_SUBTITLES, func() error { return s.writeSubtitles(ctx, tx, w, refs) }},
			{fractalv1.Export_MARKERS, func() error { return writeMarkers(ctx, tx, w, refs) }},
			{fractalv1.Export_CATALOG_METADATA, func() error { return writeMetadata(ctx, tx, w, refs) }},
			{fractalv1.Export_TRANSCODE_HISTORY, func() error { return writeHistory(ctx, tx, w, refs) }},
		} {
			if has(part.scope) {
				if err := part.write(); err != nil {
					return err
				}
			}
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		return writeReferences(ctx, tx, w, refs)
	})
	if err != nil {
		return err
	}
	var scopes []string
	for _, scope := range e.Scopes {
		scopes = append(scopes, scope.String())
	}
	m, err := json.Marshal(manifest{
		FormatVersion: FormatVersion, CreateTime: s.now().UnixMicro(), Scopes: scopes,
		IncludeCredentials: e.IncludeCredentials, RecordCounts: w.counts,
	})
	if err != nil {
		return err
	}
	return w.add("manifest.json", m)
}

func (s *Service) writeConfig(ctx context.Context, w *writer, e *fractalv1.Export, has func(fractalv1.Export_Scope) bool) error {
	if has(fractalv1.Export_SETTINGS) {
		cur, err := s.o.Settings.Get(ctx)
		if err != nil {
			return err
		}
		cur.Etag, cur.UpdateTime, cur.TmdbApiKeySet, cur.TmdbApiKeyHint = "", nil, false, ""
		if e.IncludeCredentials {
			cur.TmdbApiKey = s.o.Settings.TMDBAPIKey()
		}
		if err := messages(w, "settings", []*fractalv1.Settings{cur}); err != nil {
			return err
		}
	}
	if has(fractalv1.Export_STORAGE_LOCATIONS) {
		list, err := each(ctx, s, "SELECT id FROM storage_locations ORDER BY id", func(id string) (*fractalv1.StorageLocation, error) {
			return s.o.Locations.Get(ctx, id)
		})
		if err != nil {
			return err
		}
		if err := messages(w, "storageLocations", list); err != nil {
			return err
		}
	}
	if has(fractalv1.Export_LIBRARIES) {
		list, err := each(ctx, s, "SELECT id FROM libraries ORDER BY id", func(id string) (*fractalv1.Library, error) {
			return s.o.Library.GetLibrary(ctx, catalog.Everything, id)
		})
		if err != nil {
			return err
		}
		if err := messages(w, "libraries", list); err != nil {
			return err
		}
	}
	if has(fractalv1.Export_TRANSCODE_PROFILES) {
		list, err := each(ctx, s, "SELECT id FROM transcode_profiles ORDER BY id", func(id string) (*fractalv1.TranscodeProfile, error) {
			return s.o.Profiles.Get(ctx, id)
		})
		if err != nil {
			return err
		}
		if err := messages(w, "transcodeProfiles", list); err != nil {
			return err
		}
	}
	return nil
}

// wanted is a condition on a column of user IDs, and its argument.
func wanted(column string, users []string) (string, string) {
	if len(users) == 0 {
		return "? = ''", ""
	}
	return column + " IN (SELECT value FROM json_each(?))", `["` + strings.Join(users, `","`) + `"]`
}

func writeUsers(ctx context.Context, tx *sql.Tx, w *writer, e *fractalv1.Export) error {
	where, arg := wanted("id", e.UserIds)
	found, err := tx.QueryContext(ctx, `SELECT id, username, display_name, email, role, permission_overrides, library_ids, enabled,
		preferences, max_concurrent_streams, password_hash FROM users WHERE `+where+" ORDER BY id", arg)
	if err != nil {
		return err
	}
	defer func() { _ = found.Close() }()
	var users []userRecord
	for found.Next() {
		var u userRecord
		if err := found.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Role, &u.Overrides, &u.LibraryIDs, &u.Enabled,
			&u.Preferences, &u.Streams, &u.Password); err != nil {
			return err
		}
		users = append(users, u)
	}
	if err := found.Err(); err != nil {
		return err
	}
	for i := range users {
		u := &users[i]
		if !e.IncludeCredentials {
			u.Password = ""
			continue
		}
		keys, err := tx.QueryContext(ctx, `SELECT id, display_name, permissions, prefix, secret_hash, expire_time, create_time
			FROM api_keys WHERE user_id = ? ORDER BY id`, u.ID)
		if err != nil {
			return err
		}
		for keys.Next() {
			var k apiKeyRecord
			if err := keys.Scan(&k.ID, &k.DisplayName, &k.Permissions, &k.Prefix, &k.SecretHash, &k.ExpireTime, &k.CreateTime); err != nil {
				_ = keys.Close()
				return err
			}
			u.APIKeys = append(u.APIKeys, k)
		}
		if err := errors.Join(keys.Err(), keys.Close()); err != nil {
			return err
		}
	}
	return records(w, "users", users)
}

func writeWorkers(ctx context.Context, tx *sql.Tx, w *writer, credentials bool) error {
	pools, workers := slices.Clone(poolColumns), slices.Clone(workerColumns)
	if credentials {
		pools, workers = append(pools, poolSecrets...), append(workers, workerSecrets...)
	}
	list, err := rows(ctx, tx, "SELECT "+strings.Join(pools, ", ")+" FROM worker_pools ORDER BY id")
	if err != nil {
		return err
	}
	if err := records(w, "workerPools", list); err != nil {
		return err
	}
	// Ephemeral workers come and go, and the built-in one is the server's.
	list, err = rows(ctx, tx, "SELECT "+strings.Join(workers, ", ")+" FROM workers WHERE class = 1 AND builtin = 0 ORDER BY id")
	if err != nil {
		return err
	}
	return records(w, "workers", list)
}

func writeWatchStates(ctx context.Context, tx *sql.Tx, w *writer, e *fractalv1.Export, subject string, refs references) error {
	where, arg := wanted("w.user_id", e.UserIds)
	// Someone's own export holds nothing of libraries they are not let into.
	seen := "1"
	if subject != "" {
		seen = `(SELECT json_array_length(u.library_ids) = 0 OR coalesce(i.library_id, t.library_id)
			IN (SELECT value FROM json_each(u.library_ids)))`
	}
	found, err := tx.QueryContext(ctx, `SELECT w.user_id, u.username, coalesce(w.item_id, ''), coalesce(w.tv_show_id, ''), w.position,
		w.played, w.play_count, w.counted, w.favorite, w.audio_language_code, w.subtitle_track_id, w.subtitles_enabled,
		w.last_profile_id, w.last_device_id, w.last_device_name, w.first_played_time, w.last_played_time, w.played_time, w.update_time
		FROM watch_states w JOIN users u ON u.id = w.user_id
		LEFT JOIN items i ON i.id = w.item_id LEFT JOIN tv_shows t ON t.id = w.tv_show_id
		WHERE `+where+" AND "+seen+" ORDER BY w.user_id, w.item_id, w.tv_show_id", arg)
	if err != nil {
		return err
	}
	defer func() { _ = found.Close() }()
	var states []watchRecord
	for found.Next() {
		var r watchRecord
		if err := found.Scan(&r.UserID, &r.Username, &r.ItemID, &r.ShowID, &r.Position, &r.Played, &r.PlayCount, &r.Counted, &r.Favorite,
			&r.AudioLanguage, &r.SubtitleTrackID, &r.Subtitles, &r.ProfileID, &r.DeviceID, &r.DeviceName, &r.FirstPlayed, &r.LastPlayed,
			&r.PlayedTime, &r.UpdateTime); err != nil {
			return err
		}
		if r.ItemID != "" {
			refs.items[r.ItemID] = true
		} else {
			refs.shows[r.ShowID] = true
		}
		states = append(states, r)
	}
	if err := found.Err(); err != nil {
		return err
	}
	return records(w, "watchStates", states)
}

func (s *Service) writeSubtitles(ctx context.Context, tx *sql.Tx, w *writer, refs references) error {
	found, err := tx.QueryContext(ctx, `SELECT id, item_id, language_code, display_label, format, origin, source_stream_index,
		source_file_path, source_size, source_mtime, is_forced, is_hearing_impaired, is_default, enabled, offset_us, rate_factor,
		anchor_us, sync_state, cue_count, character_encoding, first_cue_us, last_cue_us, create_time
		FROM subtitle_tracks ORDER BY item_id, create_time, id`)
	if err != nil {
		return err
	}
	defer func() { _ = found.Close() }()
	var all []subtitleRecord
	for found.Next() {
		var r subtitleRecord
		var beside string
		if err := found.Scan(&r.ID, &r.ItemID, &r.Language, &r.Label, &r.Format, &r.Origin, &r.Stream, &beside, &r.SourceSize,
			&r.SourceMtime, &r.Forced, &r.Hearing, &r.Default, &r.Enabled, &r.OffsetUs, &r.Rate, &r.AnchorUs, &r.SyncState, &r.Cues,
			&r.Encoding, &r.FirstCueUs, &r.LastCueUs, &r.CreateTime); err != nil {
			return err
		}
		if beside != "" {
			r.Sidecar = filepath.Base(beside)
		}
		all = append(all, r)
	}
	if err := found.Err(); err != nil {
		return err
	}
	kept := all[:0]
	for _, r := range all {
		data, err := os.ReadFile(s.o.Subtitles.Path(r.ID))
		if errors.Is(err, fs.ErrNotExist) {
			s.o.Log.Warn("a subtitle file is missing from the export", "track", r.ID)
			continue
		}
		if err != nil {
			return err
		}
		if err := w.add(path.Join("subtitles", r.ID), data); err != nil {
			return err
		}
		refs.items[r.ItemID] = true
		kept = append(kept, r)
	}
	return records(w, "subtitles", kept)
}

func writeMarkers(ctx context.Context, tx *sql.Tx, w *writer, refs references) error {
	found, err := tx.QueryContext(ctx, `SELECT item_id, type, start_us, end_us, skip_to_us, source, confidence, enabled
		FROM markers ORDER BY item_id, start_us, id`)
	if err != nil {
		return err
	}
	defer func() { _ = found.Close() }()
	var all []markerRecord
	for found.Next() {
		var r markerRecord
		if err := found.Scan(&r.ItemID, &r.Type, &r.StartUs, &r.EndUs, &r.SkipToUs, &r.Source, &r.Confidence, &r.Enabled); err != nil {
			return err
		}
		refs.items[r.ItemID] = true
		all = append(all, r)
	}
	if err := found.Err(); err != nil {
		return err
	}
	return records(w, "markers", all)
}

func writeMetadata(ctx context.Context, tx *sql.Tx, w *writer, refs references) error {
	for _, part := range []struct {
		name, table, id string
		columns         []string
		of              map[string]bool
	}{
		{"movies", "movies", "id", movieColumns, refs.items},
		{"episodes", "episodes", "id", episodeColumns, refs.items},
		{"tvShows", "tv_shows", "id", showColumns, refs.shows},
		{"seasons", "seasons", "tv_show_id", seasonColumns, refs.shows},
	} {
		columns := part.id + " AS record_id, " + strings.Join(part.columns, ", ")
		if part.name == "seasons" {
			columns += ", season_number AS record_season"
		}
		found, err := rows(ctx, tx, "SELECT "+columns+" FROM "+part.table+" ORDER BY 1")
		if err != nil {
			return err
		}
		out := make([]metadataRecord, 0, len(found))
		for _, r := range found {
			m := metadataRecord{Values: r}
			m.ID, _ = r["record_id"].(string)
			if n, ok := r["record_season"].(int64); ok {
				season := int(n)
				m.Season = &season
			}
			delete(r, "record_id")
			delete(r, "record_season")
			part.of[m.ID] = true
			out = append(out, m)
		}
		if err := records(w, part.name, out); err != nil {
			return err
		}
	}
	return nil
}

func writeHistory(ctx context.Context, tx *sql.Tx, w *writer, refs references) error {
	// Jobs that have ended: the others are work for this server.
	found, err := rows(ctx, tx, "SELECT item_id, "+strings.Join(jobColumns, ", ")+
		" FROM transcode_jobs WHERE state IN (3, 4, 5) ORDER BY create_time, id")
	if err != nil {
		return err
	}
	out := make([]jobRecord, 0, len(found))
	for _, job := range found {
		item, _ := job["item_id"].(string)
		refs.items[item] = true
		tasks, err := rows(ctx, tx, "SELECT "+strings.Join(taskColumns, ", ")+
			" FROM transcode_tasks WHERE job_id = ? ORDER BY position", job["id"])
		if err != nil {
			return err
		}
		out = append(out, jobRecord{Job: job, Tasks: tasks})
	}
	return records(w, "transcodeJobs", out)
}

// below is a file's path below its library directory.
func below(directories []string, file string) string {
	for _, dir := range directories {
		if rel, err := filepath.Rel(dir, file); err == nil && filepath.IsLocal(rel) {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.Base(file)
}

// writeReferences says what the items and shows that records name were.
func writeReferences(ctx context.Context, tx *sql.Tx, w *writer, refs references) error {
	libraries, err := directories(ctx, tx)
	if err != nil {
		return err
	}
	items, err := catalogItems(ctx, tx, libraries)
	if err != nil {
		return err
	}
	var outItems []itemRecord
	for _, item := range items {
		if refs.items[item.ID] {
			outItems = append(outItems, item.itemRecord)
			if item.ShowID != "" {
				refs.shows[item.ShowID] = true
			}
		}
	}
	shows, err := catalogShows(ctx, tx)
	if err != nil {
		return err
	}
	shows = slices.DeleteFunc(shows, func(r showRecord) bool { return !refs.shows[r.ID] })
	if err := records(w, "items", outItems); err != nil {
		return err
	}
	return records(w, "shows", shows)
}
