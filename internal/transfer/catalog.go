package transfer

// What the catalog holds, as it bears on finding the same thing in another.

import (
	"context"
	"database/sql"
	"encoding/json"
)

type library struct {
	id          string
	content     int
	directories []string
}

func directories(ctx context.Context, tx *sql.Tx) (map[string]library, error) {
	found, err := tx.QueryContext(ctx, "SELECT id, content_type, directories FROM libraries")
	if err != nil {
		return nil, err
	}
	defer func() { _ = found.Close() }()
	out := map[string]library{}
	for found.Next() {
		var l library
		var dirs string
		if err := found.Scan(&l.id, &l.content, &dirs); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(dirs), &l.directories); err != nil {
			return nil, err
		}
		out[l.id] = l
	}
	return out, found.Err()
}

type catalogItem struct {
	itemRecord
	file    string
	missing bool
}

func catalogItems(ctx context.Context, tx *sql.Tx, libraries map[string]library) ([]catalogItem, error) {
	found, err := tx.QueryContext(ctx, `SELECT i.id, i.kind, i.library_id, i.file_path, i.missing_since IS NOT NULL,
		coalesce(m.tmdb_id, t.tmdb_id, 0), coalesce(e.tv_show_id, ''), coalesce(e.season_number, 0), coalesce(e.episode_number, 0)
		FROM items i LEFT JOIN movies m ON m.id = i.id LEFT JOIN episodes e ON e.id = i.id
		LEFT JOIN tv_shows t ON t.id = e.tv_show_id ORDER BY i.id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = found.Close() }()
	var out []catalogItem
	for found.Next() {
		var item catalogItem
		var kind int
		if err := found.Scan(&item.ID, &kind, &item.Library, &item.file, &item.missing, &item.TmdbID, &item.ShowID, &item.Season,
			&item.Episode); err != nil {
			return nil, err
		}
		item.Movie = kind == 1
		item.Path = below(libraries[item.Library].directories, item.file)
		out = append(out, item)
	}
	return out, found.Err()
}

func catalogShows(ctx context.Context, tx *sql.Tx) ([]showRecord, error) {
	found, err := tx.QueryContext(ctx, "SELECT id, library_id, tmdb_id, title FROM tv_shows ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer func() { _ = found.Close() }()
	var out []showRecord
	for found.Next() {
		var r showRecord
		if err := found.Scan(&r.ID, &r.Library, &r.TmdbID, &r.Title); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, found.Err()
}
