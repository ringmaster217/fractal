package transfer

// Finding in this catalog what an archive's records were about (spec section
// 7.10): by library-relative path, and failing that by provider ID. IDs are not
// used, as another server gave the same files others.

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
)

type candidate struct {
	id, library string
	missing     bool
}

// choose picks the one the record means, or none if several could be it.
func choose(all []candidate, library string) string {
	narrow := func(keep func(candidate) bool) {
		if len(all) > 1 {
			if left := slices.DeleteFunc(slices.Clone(all), func(c candidate) bool { return !keep(c) }); len(left) > 0 {
				all = left
			}
		}
	}
	narrow(func(c candidate) bool { return !c.missing })
	narrow(func(c candidate) bool { return c.library == library })
	if len(all) != 1 {
		return ""
	}
	return all[0].id
}

type matcher struct {
	items map[string]itemRecord // the archive's, by its IDs
	shows map[string]showRecord

	paths, providers, showsByTmdb map[string][]candidate
	// local is what each item of this catalog is, by ID.
	local map[string]catalogItem

	// found and lost are the records looked for, by archive ID.
	found map[string]string
	lost  map[string]bool
}

func pathKey(movie bool, path string) string { return fmt.Sprintf("%t %s", movie, path) }

func providerKey(r itemRecord) string {
	if r.TmdbID == 0 {
		return ""
	}
	return fmt.Sprintf("%t %d %d %d", r.Movie, r.TmdbID, r.Season, r.Episode)
}

func newMatcher(ctx context.Context, tx *sql.Tx, dir string) (*matcher, error) {
	m := &matcher{
		items: map[string]itemRecord{}, shows: map[string]showRecord{}, paths: map[string][]candidate{},
		providers: map[string][]candidate{}, showsByTmdb: map[string][]candidate{}, local: map[string]catalogItem{},
		found: map[string]string{}, lost: map[string]bool{},
	}
	items, err := readRecords[itemRecord](dir, "items")
	if err != nil {
		return nil, err
	}
	for _, r := range items {
		m.items[r.ID] = r
	}
	shows, err := readRecords[showRecord](dir, "shows")
	if err != nil {
		return nil, err
	}
	for _, r := range shows {
		m.shows[r.ID] = r
	}
	libraries, err := directories(ctx, tx)
	if err != nil {
		return nil, err
	}
	here, err := catalogItems(ctx, tx, libraries)
	if err != nil {
		return nil, err
	}
	for _, item := range here {
		m.local[item.ID] = item
		c := candidate{item.ID, item.Library, item.missing}
		m.paths[pathKey(item.Movie, item.Path)] = append(m.paths[pathKey(item.Movie, item.Path)], c)
		if key := providerKey(item.itemRecord); key != "" {
			m.providers[key] = append(m.providers[key], c)
		}
	}
	localShows, err := catalogShows(ctx, tx)
	if err != nil {
		return nil, err
	}
	for _, show := range localShows {
		if show.TmdbID != 0 {
			key := fmt.Sprint(show.TmdbID)
			m.showsByTmdb[key] = append(m.showsByTmdb[key], candidate{id: show.ID, library: show.Library})
		}
	}
	return m, nil
}

// item returns the item here that the archive's ID meant, or "".
func (m *matcher) item(id string) string {
	if local, ok := m.found[id]; ok {
		return local
	}
	r, ok := m.items[id]
	local := ""
	if ok {
		local = choose(m.paths[pathKey(r.Movie, r.Path)], r.Library)
		if key := providerKey(r); local == "" && key != "" {
			local = choose(m.providers[key], r.Library)
		}
	}
	m.found[id] = local
	if local == "" {
		m.lost[id] = true
	}
	return local
}

// show returns the show here that the archive's ID meant, or "". A show has no
// file, so it is known by its provider ID alone.
func (m *matcher) show(id string) string {
	if local, ok := m.found[id]; ok {
		return local
	}
	r := m.shows[id]
	local := ""
	if r.TmdbID != 0 {
		local = choose(m.showsByTmdb[fmt.Sprint(r.TmdbID)], r.Library)
	}
	m.found[id] = local
	if local == "" {
		m.lost[id] = true
	}
	return local
}

// report counts what was matched and names what was not.
func (m *matcher) report(r *importRun) {
	var names []string
	for id := range m.lost {
		switch item, show := m.items[id], m.shows[id]; {
		case item.Path != "":
			names = append(names, item.Path)
		case show.Title != "":
			names = append(names, show.Title+" (show)")
		default:
			names = append(names, id)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		r.note("%s", name)
	}
	r.record.UnmatchedCount = int32(len(m.lost))
	r.record.MatchedCount = int32(len(m.found) - len(m.lost))
}
