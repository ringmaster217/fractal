package transfer

// Everything but configuration is written in one transaction, which a
// validation pass rolls back. MERGE keeps what is here where the two disagree
// and adds what is not; REPLACE takes the archive's. Neither deletes anything
// but the markers that a replaced one stands in place of.

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ringmaster217/fractal/internal/filter"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
	"github.com/ringmaster217/fractal/internal/subtitles"
)

var errDryRun = errors.New("validation only")

type dataRun struct {
	*importRun
	tx    *sql.Tx
	match *matcher
	now   int64

	users     map[string]string // archive ID → here, "" if none
	tracks    map[string]string // subtitle tracks, likewise
	changed   map[string]bool   // items to announce
	principal map[string]bool   // users to announce
	reported  map[string]bool   // accounts already in the report
	written   []string          // subtitle files added
	unusable  string            // the password hash of an account without one
}

func (r *importRun) data(ctx context.Context) error {
	s := r.s
	unusable, err := s.o.Auth.UnusablePassword(ctx)
	if err != nil {
		return err
	}
	d := &dataRun{importRun: r, unusable: unusable}
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		d.tx, d.now = tx, s.now().UnixMicro()
		d.users, d.tracks, d.changed, d.principal = map[string]string{}, map[string]string{}, map[string]bool{}, map[string]bool{}
		d.reported = map[string]bool{}
		var err error
		if d.match, err = newMatcher(ctx, tx, r.dir); err != nil {
			return err
		}
		for _, part := range []struct {
			scope fractalv1.Export_Scope
			apply func(context.Context) error
		}{
			{fractalv1.Export_USERS, d.importUsers},
			{fractalv1.Export_CATALOG_METADATA, d.importMetadata},
			{fractalv1.Export_SUBTITLES, d.importSubtitles},
			{fractalv1.Export_MARKERS, d.importMarkers},
			{fractalv1.Export_WATCH_STATES, d.importWatchStates},
			{fractalv1.Export_TRANSCODE_HISTORY, d.importHistory},
			{fractalv1.Export_WORKER_CONFIG, d.importWorkers},
		} {
			if !r.has(part.scope) {
				continue
			}
			if err := part.apply(ctx); err != nil {
				return err
			}
		}
		d.match.report(r)
		if r.record.ValidateOnly {
			return errDryRun
		}
		return nil
	})
	if err != nil {
		s.o.Subtitles.Discard(d.written...)
		switch {
		case errors.Is(err, errDryRun):
			return nil
		case strings.Contains(err.Error(), "constraint"):
			return badArchive("a record in it is not valid")
		}
		return err
	}
	ids := make([]string, 0, len(d.changed))
	for id := range d.changed {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	s.o.Library.ItemsChanged(ctx, ids)
	s.o.Library.KickMetadata()
	for id := range d.principal {
		s.o.Auth.Changed(id)
	}
	return nil
}

// one reports whether a query finds a row, and scans it.
func (d *dataRun) one(ctx context.Context, query string, args []any, dest ...any) (bool, error) {
	err := d.tx.QueryRowContext(ctx, query, args...).Scan(dest...)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (d *dataRun) exec(ctx context.Context, query string, args ...any) error {
	_, err := d.tx.ExecContext(ctx, query, args...)
	return err
}

// ---- users

func validList(encoded string) string {
	var list []string
	if json.Unmarshal([]byte(encoded), &list) != nil || list == nil {
		list = []string{}
	}
	b, _ := json.Marshal(list)
	return string(b)
}

func validObject(encoded string) string {
	var o map[string]any
	if json.Unmarshal([]byte(encoded), &o) != nil || o == nil {
		return "{}"
	}
	return encoded
}

const roleOwner = int32(fractalv1.Role_OWNER)

// mapped returns the user here that an archive's user is, or "": the one the
// request says, else the one of the same ID. A name alone is not enough, as
// giving one person's history to another is the worst an import can do.
func (d *dataRun) mapped(ctx context.Context, archiveID string) (string, error) {
	if local, ok := d.users[archiveID]; ok {
		return local, nil
	}
	local := d.record.UserIdMapping[archiveID]
	if local == "" {
		var id string
		if _, err := d.one(ctx, "SELECT id FROM users WHERE id = ?", []any{archiveID}, &id); err != nil {
			return "", err
		}
		local = id
	}
	d.users[archiveID] = local
	return local, nil
}

// account records in the report whom an archive's user is here.
func (d *dataRun) account(archiveID, username, local string, outcome fractalv1.ImportUser_Outcome) {
	if d.reported[archiveID] {
		return
	}
	d.reported[archiveID] = true
	d.record.Users = append(d.record.Users, &fractalv1.ImportUser{
		ArchiveUserId: archiveID, Username: username, LocalUserId: local, Outcome: outcome,
	})
}

func (d *dataRun) unknownUser(username, id string) {
	d.account(id, username, "", fractalv1.ImportUser_UNMATCHED)
	d.note("user %s (%s): map them to a user here with userIdMapping", username, id)
}

func (d *dataRun) importUsers(ctx context.Context) error {
	list, err := readRecords[userRecord](d.dir, "users")
	if err != nil {
		return err
	}
	for _, u := range list {
		if u.ID == "" || u.Username == "" || u.Role < 1 || u.Role > int32(fractalv1.Role_GUEST) {
			return badArchive("a user in it is not valid")
		}
		local, err := d.mapped(ctx, u.ID)
		if err != nil {
			return err
		}
		if local == "" {
			taken, err := d.one(ctx, "SELECT 1 FROM users WHERE username_key = ?", []any{filter.Fold(u.Username)}, new(int))
			if err != nil {
				return err
			}
			if taken {
				d.unknownUser(u.Username, u.ID)
				continue
			}
			if err := d.addUser(ctx, u); err != nil {
				return err
			}
			d.account(u.ID, u.Username, d.users[u.ID], fractalv1.ImportUser_CREATED)
			continue
		}
		var role int32
		var password string
		found, err := d.one(ctx, "SELECT role, password_hash FROM users WHERE id = ?", []any{local}, &role, &password)
		if err != nil {
			return err
		}
		if !found {
			continue
		}
		d.account(u.ID, u.Username, local, fractalv1.ImportUser_MATCHED)
		// No one but the owner changes the owner's account.
		if role == roleOwner && !d.owner {
			if d.replace() {
				d.note("user %s: only the owner can import into the owner's account", u.Username)
			}
			continue
		}
		added, err := d.addKeys(ctx, local, u.APIKeys)
		if err != nil {
			return err
		}
		if !d.replace() {
			if added {
				d.count("users")
				d.principal[local] = true
			}
			continue
		}
		// The owner stays the owner, and no one else becomes one.
		if role == roleOwner {
			u.Role, u.Enabled = roleOwner, true
		} else if u.Role == roleOwner {
			u.Role = int32(fractalv1.Role_ADMIN)
		}
		if u.Password != "" && u.Password != password && local != d.caller {
			password = u.Password
			if err := d.exec(ctx, "DELETE FROM sessions WHERE user_id = ?", local); err != nil {
				return err
			}
		}
		err = d.exec(ctx, `UPDATE users SET display_name = ?, email = ?, role = ?, permission_overrides = ?, library_ids = ?,
			enabled = ?, preferences = ?, max_concurrent_streams = ?, password_hash = ?, update_time = ? WHERE id = ?`,
			u.DisplayName, u.Email, u.Role, validList(u.Overrides), validList(u.LibraryIDs), u.Enabled, validObject(u.Preferences),
			max(u.Streams, 0), password, d.now, local)
		if err != nil {
			return err
		}
		d.count("users")
		d.principal[local] = true
	}
	return nil
}

func (d *dataRun) addUser(ctx context.Context, u userRecord) error {
	if u.Role == roleOwner {
		u.Role = int32(fractalv1.Role_ADMIN)
	}
	if u.Password == "" {
		u.Password = d.unusable
	}
	id := u.ID
	if !store.ValidID(id) {
		id = store.NewID(store.PrefixUser)
	}
	err := d.exec(ctx, `INSERT INTO users (id, username, username_key, display_name, email, password_hash, role,
		permission_overrides, library_ids, enabled, preferences, max_concurrent_streams, password_update_time, create_time,
		update_time) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, u.Username, filter.Fold(u.Username), u.DisplayName, u.Email, u.Password, u.Role, validList(u.Overrides),
		validList(u.LibraryIDs), u.Enabled, validObject(u.Preferences), max(u.Streams, 0), d.now, d.now, d.now)
	if err != nil {
		return err
	}
	d.users[u.ID] = id
	d.count("users")
	_, err = d.addKeys(ctx, id, u.APIKeys)
	return err
}

func (d *dataRun) addKeys(ctx context.Context, userID string, keys []apiKeyRecord) (added bool, err error) {
	for _, k := range keys {
		there, err := d.one(ctx, "SELECT 1 FROM api_keys WHERE secret_hash = ?", []any{k.SecretHash}, new(int))
		if err != nil {
			return false, err
		}
		if there || k.SecretHash == "" {
			continue
		}
		id := k.ID
		if taken, err := d.one(ctx, "SELECT 1 FROM api_keys WHERE id = ?", []any{id}, new(int)); err != nil {
			return false, err
		} else if taken || !store.ValidID(id) {
			id = store.NewID(store.PrefixAPIKey)
		}
		if err := d.exec(ctx, `INSERT INTO api_keys (id, user_id, display_name, permissions, prefix, secret_hash, expire_time,
			create_time) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, userID, k.DisplayName, validList(k.Permissions), k.Prefix,
			k.SecretHash, k.ExpireTime, k.CreateTime); err != nil {
			return false, err
		}
		added = true
	}
	return added, nil
}

// ---- catalog metadata

func number(r row, name string) int64 {
	if n, ok := r[name].(json.Number); ok {
		v, _ := n.Int64()
		return v
	}
	return 0
}

func (d *dataRun) importMetadata(ctx context.Context) error {
	const matched = int64(fractalv1.MetadataState_MATCHED)
	for _, part := range []struct {
		name, table string
		columns     []string
		local       func(string) string
	}{
		{"movies", "movies", movieColumns, d.match.item},
		{"episodes", "episodes", episodeColumns, d.match.item},
		{"tvShows", "tv_shows", showColumns, d.match.show},
		{"seasons", "seasons", seasonColumns, d.match.show},
	} {
		list, err := readRecords[metadataRecord](d.dir, part.name)
		if err != nil {
			return err
		}
		for _, rec := range list {
			local := part.local(rec.ID)
			if local == "" {
				continue
			}
			where, args := "id = ?", []any{local}
			state, tmdb := "metadata_state", "tmdb_id"
			if part.name == "seasons" {
				if rec.Season == nil {
					return badArchive("a season in it has no number")
				}
				where, args, state = "tv_show_id = ? AND season_number = ?", []any{local, *rec.Season}, "0"
			}
			var hereState, hereTmdb, locked int64
			found, err := d.one(ctx, "SELECT "+state+", "+tmdb+", metadata_locked FROM "+part.table+" WHERE "+where, args,
				&hereState, &hereTmdb, &locked)
			if err != nil {
				return err
			}
			if !found || (locked == 1 && !d.replace()) {
				continue
			}
			theirs := number(rec.Values, "tmdb_id")
			switch {
			case number(rec.Values, "metadata_locked") == 1:
				// Someone edited it: that is what cannot be looked up again.
				names, values, err := values(rec.Values, part.columns)
				if err != nil {
					return badArchive("%v", err)
				}
				if err := update(ctx, d.tx, part.table, names, values, where, args...); err != nil {
					return err
				}
			case part.name != "seasons" && theirs > 0 && theirs != hereTmdb && locked == 0 && (hereState != matched || d.replace()):
				// Which title it is: the rest is looked up.
				if err := d.exec(ctx, "UPDATE "+part.table+" SET tmdb_id = ?, metadata_state = ? WHERE "+where,
					append([]any{theirs, int64(fractalv1.MetadataState_PENDING)}, args...)...); err != nil {
					return err
				}
			default:
				continue
			}
			d.count(part.name)
			switch part.name {
			case "movies", "episodes":
				d.changed[local] = true
				err = d.exec(ctx, "UPDATE items SET revision = revision + 1, update_time = ? WHERE id = ?", d.now, local)
			default:
				err = d.exec(ctx, "UPDATE "+part.table+" SET revision = revision + 1, update_time = ? WHERE "+where,
					append([]any{d.now}, args...)...)
			}
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// ---- subtitles

// existing returns the track here that the record is, or "".
func (d *dataRun) existing(ctx context.Context, item string, r subtitleRecord, data []byte) (string, error) {
	found, err := rows(ctx, d.tx, `SELECT id, language_code, origin, source_stream_index, source_file_path, size_bytes
		FROM subtitle_tracks WHERE item_id = ?`, item)
	if err != nil {
		return "", err
	}
	for _, t := range found {
		id, _ := t["id"].(string)
		if t["origin"] != int64(r.Origin) {
			continue
		}
		switch fractalv1.SubtitleTrack_Origin(r.Origin) {
		case fractalv1.SubtitleTrack_EMBEDDED:
			if t["source_stream_index"] == int64(r.Stream) {
				return id, nil
			}
		case fractalv1.SubtitleTrack_SIDECAR:
			if beside, _ := t["source_file_path"].(string); filepath.Base(beside) == r.Sidecar {
				return id, nil
			}
		default:
			if t["language_code"] != r.Language || t["size_bytes"] != int64(len(data)) {
				continue
			}
			here, err := os.ReadFile(d.s.o.Subtitles.Path(id))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return "", err
			}
			if bytes.Equal(here, data) {
				return id, nil
			}
		}
	}
	return "", nil
}

func (d *dataRun) importSubtitles(ctx context.Context) error {
	list, err := readRecords[subtitleRecord](d.dir, "subtitles")
	if err != nil {
		return err
	}
	for _, r := range list {
		_, format := fractalv1.SubtitleTrack_Format_name[r.Format]
		_, origin := fractalv1.SubtitleTrack_Origin_name[r.Origin]
		if !subtitleName.MatchString("subtitles/"+r.ID) || !format || r.Format == 0 || !origin || r.Origin == 0 ||
			r.Language == "" || !(r.Rate > 0) {
			return badArchive("a subtitle track in it is not valid")
		}
		item := d.match.item(r.ItemID)
		if item == "" {
			continue
		}
		file := filepath.Join(d.dir, "subtitles", r.ID)
		if info, err := os.Stat(file); err != nil || info.Size() > subtitles.MaxFile {
			return badArchive("the file of subtitle track %s is missing or too large", r.ID)
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		id, err := d.existing(ctx, item, r, data)
		if err != nil {
			return err
		}
		if id != "" {
			d.tracks[r.ID] = id
			if !d.replace() {
				continue
			}
			if r.Default {
				if err := d.clearDefault(ctx, item, r.Language, id); err != nil {
					return err
				}
			}
			if err := d.exec(ctx, `UPDATE subtitle_tracks SET display_label = ?, is_forced = ?, is_hearing_impaired = ?, is_default = ?,
				enabled = ?, offset_us = ?, rate_factor = ?, anchor_us = ?, sync_state = ?, revision = revision + 1, update_time = ?
				WHERE id = ?`, r.Label, r.Forced, r.Hearing, r.Default, r.Enabled, r.OffsetUs, r.Rate, r.AnchorUs, r.SyncState,
				d.now, id); err != nil {
				return err
			}
		} else {
			id = store.NewID(store.PrefixSubtitle)
			beside := ""
			if name := filepath.Base(r.Sidecar); r.Sidecar != "" && name == r.Sidecar && filepath.IsLocal(name) {
				beside = filepath.Join(filepath.Dir(d.match.local[item].file), name)
			}
			if r.Default {
				if d.replace() {
					err = d.clearDefault(ctx, item, r.Language, id)
				} else {
					var has bool
					has, err = d.one(ctx, "SELECT 1 FROM subtitle_tracks WHERE item_id = ? AND language_code = ? AND is_default = 1",
						[]any{item, r.Language}, new(int))
					r.Default = !has
				}
				if err != nil {
					return err
				}
			}
			if !d.record.ValidateOnly {
				if err := d.s.o.Subtitles.Restore(id, data); err != nil {
					return err
				}
				d.written = append(d.written, id)
			}
			if err := d.exec(ctx, `INSERT INTO subtitle_tracks (id, item_id, language_code, display_label, format, origin,
				source_stream_index, source_file_path, source_size, source_mtime, is_forced, is_hearing_impaired, is_default,
				enabled, offset_us, rate_factor, anchor_us, sync_state, cue_count, size_bytes, character_encoding, first_cue_us,
				last_cue_us, create_time, update_time)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				id, item, r.Language, r.Label, r.Format, r.Origin, r.Stream, beside, r.SourceSize, r.SourceMtime, r.Forced,
				r.Hearing, r.Default, r.Enabled, r.OffsetUs, r.Rate, r.AnchorUs, r.SyncState, r.Cues, len(data), r.Encoding,
				r.FirstCueUs, r.LastCueUs, r.CreateTime, d.now); err != nil {
				return err
			}
			d.tracks[r.ID] = id
		}
		d.count("subtitles")
		d.changed[item] = true
	}
	return nil
}

func (d *dataRun) clearDefault(ctx context.Context, item, language, except string) error {
	return d.exec(ctx, `UPDATE subtitle_tracks SET is_default = 0, revision = revision + 1, update_time = ?
		WHERE item_id = ? AND language_code = ? AND is_default = 1 AND id != ?`, d.now, item, language, except)
}

// ---- markers

func (d *dataRun) importMarkers(ctx context.Context) error {
	list, err := readRecords[markerRecord](d.dir, "markers")
	if err != nil {
		return err
	}
	cleared := map[[2]any]bool{}
	for _, r := range list {
		_, kind := fractalv1.Marker_Type_name[r.Type]
		_, source := fractalv1.Marker_Source_name[r.Source]
		if !kind || r.Type == 0 || !source || r.StartUs < 0 || r.EndUs <= r.StartUs {
			return badArchive("a marker in it is not valid")
		}
		item := d.match.item(r.ItemID)
		if item == "" {
			continue
		}
		same, err := d.one(ctx, "SELECT 1 FROM markers WHERE item_id = ? AND type = ? AND start_us = ? AND end_us = ? AND enabled = ?",
			[]any{item, r.Type, r.StartUs, r.EndUs, r.Enabled}, new(int))
		if err != nil {
			return err
		}
		if d.replace() {
			// Those of this type that are here give way, once, to the archive's.
			if key := [2]any{item, r.Type}; !cleared[key] {
				cleared[key] = true
				var theirs []string
				for _, o := range list {
					if o.Type == r.Type && d.match.item(o.ItemID) == item {
						theirs = append(theirs, o.identity())
					}
				}
				here, err := rows(ctx, d.tx, "SELECT id, start_us, end_us, enabled FROM markers WHERE item_id = ? AND type = ?", item, r.Type)
				if err != nil {
					return err
				}
				for _, h := range here {
					start, _ := h["start_us"].(int64)
					end, _ := h["end_us"].(int64)
					enabled, _ := h["enabled"].(int64)
					if !slices.Contains(theirs, markerRecord{StartUs: start, EndUs: end, Enabled: enabled == 1}.identity()) {
						if err := d.exec(ctx, "DELETE FROM markers WHERE id = ?", h["id"]); err != nil {
							return err
						}
					}
				}
			}
		}
		if same {
			continue
		}
		if !d.replace() {
			// A marker of the type over the same stretch is this server's answer.
			overlaps, err := d.one(ctx, "SELECT 1 FROM markers WHERE item_id = ? AND type = ? AND start_us < ? AND end_us > ?",
				[]any{item, r.Type, r.EndUs, r.StartUs}, new(int))
			if err != nil {
				return err
			}
			if overlaps {
				continue
			}
		}
		if err := d.exec(ctx, `INSERT INTO markers (id, item_id, type, start_us, end_us, skip_to_us, source, confidence, enabled,
			create_time, update_time) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, store.NewID(store.PrefixMarker), item, r.Type,
			r.StartUs, r.EndUs, r.SkipToUs, r.Source, r.Confidence, r.Enabled, d.now, d.now); err != nil {
			return err
		}
		d.count("markers")
		d.changed[item] = true
	}
	return nil
}

func (r markerRecord) identity() string {
	b, _ := json.Marshal([]any{r.StartUs, r.EndUs, r.Enabled})
	return string(b)
}

// ---- watch states

func (d *dataRun) importWatchStates(ctx context.Context) error {
	list, err := readRecords[watchRecord](d.dir, "watchStates")
	if err != nil {
		return err
	}
	for _, r := range list {
		if (r.ItemID == "") == (r.ShowID == "") || r.Position < 0 || r.PlayCount < 0 {
			return badArchive("a watch state in it is not valid")
		}
		user, err := d.mapped(ctx, r.UserID)
		if err != nil {
			return err
		}
		column, target := "item_id", ""
		if r.ItemID != "" {
			target = d.match.item(r.ItemID)
		} else {
			column, target = "tv_show_id", d.match.show(r.ShowID)
		}
		if user == "" {
			d.unknownUser(r.Username, r.UserID)
			continue
		}
		d.account(r.UserID, r.Username, user, fractalv1.ImportUser_MATCHED)
		if target == "" {
			continue
		}
		track := d.tracks[r.SubtitleTrackID]
		if track == "" && r.SubtitleTrackID != "" {
			if _, err := d.one(ctx, "SELECT id FROM subtitle_tracks WHERE id = ? AND item_id = ?",
				[]any{r.SubtitleTrackID, target}, &track); err != nil {
				return err
			}
		}
		there, err := d.one(ctx, "SELECT 1 FROM watch_states WHERE user_id = ? AND "+column+" = ?", []any{user, target}, new(int))
		if err != nil {
			return err
		}
		if there && !d.replace() {
			continue
		}
		names := []string{
			"position", "played", "play_count", "counted", "favorite", "audio_language_code", "subtitle_track_id",
			"subtitles_enabled", "last_profile_id", "last_device_id", "last_device_name", "first_played_time", "last_played_time",
			"played_time", "update_time",
		}
		args := []any{
			r.Position, r.Played, r.PlayCount, r.Counted, r.Favorite, r.AudioLanguage, track, r.Subtitles, r.ProfileID, r.DeviceID,
			r.DeviceName, r.FirstPlayed, r.LastPlayed, r.PlayedTime, r.UpdateTime,
		}
		if there {
			err = update(ctx, d.tx, "watch_states", names, args, "user_id = ? AND "+column+" = ?", user, target)
		} else {
			err = insert(ctx, d.tx, "watch_states", append(names, "user_id", column), append(args, user, target))
		}
		if err != nil {
			return err
		}
		d.count("watchStates")
	}
	return nil
}

// ---- history and workers

func (d *dataRun) importHistory(ctx context.Context) error {
	list, err := readRecords[jobRecord](d.dir, "transcodeJobs")
	if err != nil {
		return err
	}
	for _, rec := range list {
		id, _ := rec.Job["id"].(string)
		archiveItem, _ := rec.Job["item_id"].(string)
		state := number(rec.Job, "state")
		if !store.ValidID(id) || state < int64(fractalv1.TranscodeJob_SUCCEEDED) || state > int64(fractalv1.TranscodeJob_CANCELLED) {
			return badArchive("a job in it is not valid")
		}
		item := d.match.item(archiveItem)
		if item == "" {
			continue
		}
		there, err := d.one(ctx, "SELECT 1 FROM transcode_jobs WHERE id = ?", []any{id}, new(int))
		if err != nil {
			return err
		}
		if there {
			continue
		}
		creator, _ := rec.Job["creator_id"].(string)
		if local, err := d.mapped(ctx, creator); err != nil {
			return err
		} else if local != "" {
			rec.Job["creator_id"] = local
		}
		names, args, err := values(rec.Job, jobColumns)
		if err != nil {
			return badArchive("%v", err)
		}
		here := d.match.local[item]
		kind := 2
		if here.Movie {
			kind = 1
		}
		if err := insert(ctx, d.tx, "transcode_jobs", append(names, "item_id", "item_kind", "library_id"),
			append(args, item, kind, here.Library)); err != nil {
			return err
		}
		for _, task := range rec.Tasks {
			names, args, err := values(task, taskColumns)
			if err != nil {
				return badArchive("%v", err)
			}
			if err := insert(ctx, d.tx, "transcode_tasks", append(names, "id", "job_id"),
				append(args, store.NewID(store.PrefixTask), id)); err != nil {
				return err
			}
		}
		d.count("transcodeJobs")
	}
	return nil
}

func (d *dataRun) importWorkers(ctx context.Context) error {
	offline := int64(fractalv1.Worker_OFFLINE)
	for _, part := range []struct {
		name, table     string
		columns, secret []string
		extra           []string
		values          []any
	}{
		{"workerPools", "worker_pools", poolColumns, poolSecrets, nil, nil},
		{"workers", "workers", workerColumns, workerSecrets, []string{"class", "state"}, []any{1, offline}},
	} {
		list, err := readRecords[row](d.dir, part.name)
		if err != nil {
			return err
		}
		for _, rec := range list {
			id, _ := rec["id"].(string)
			if !store.ValidID(id) || strings.EqualFold(id, "builtin") {
				return badArchive("a worker or pool in it is not valid")
			}
			there, err := d.one(ctx, "SELECT 1 FROM "+part.table+" WHERE id = ? COLLATE NOCASE", []any{id}, new(int))
			if err != nil {
				return err
			}
			if there && !d.replace() {
				continue
			}
			names, args, err := values(rec, slices.Concat(part.columns, part.secret))
			if err != nil {
				return badArchive("%v", err)
			}
			if there {
				err = update(ctx, d.tx, part.table, names, args, "id = ? COLLATE NOCASE", id)
			} else {
				if part.name == "workerPools" && !slices.Contains(names, "token_hash") {
					// No token enrolls with it until one is made.
					names, args = append(names, "token_hash", "token_prefix"), append(args, "", "")
				}
				err = insert(ctx, d.tx, part.table, append(names, part.extra...), append(args, part.values...))
			}
			if err != nil {
				return err
			}
			d.count(part.name)
		}
	}
	return nil
}
