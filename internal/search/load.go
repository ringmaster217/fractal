package search

// Reading what is to be indexed.

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/ringmaster217/fractal/internal/catalog/images"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// contents is which parts of titles are indexed (SearchSettings).
type contents struct{ paths, overviews bool }

// keys is the documents to read; nil reads them all.
type keys []string

func list(values []string) string {
	b, _ := json.Marshal(values)
	return string(b)
}

// only restricts a query to the keys, which column holds.
func (k keys) only(column string) (string, []any) {
	if k == nil {
		return "1", nil
	}
	return column + " IN (SELECT value FROM json_each(?))", []any{list(k)}
}

func rows(ctx context.Context, tx *sql.Tx, query string, args []any, scan func(func(...any) error) error) error {
	r, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	for r.Next() {
		if err := scan(r.Scan); err != nil {
			return err
		}
	}
	return r.Err()
}

// relative is the path of a file as someone who put it there knows it: from its
// library's directory, without the extension.
func relative(directories []string, path string) string {
	path = filepath.ToSlash(path)
	best := path
	for _, dir := range directories {
		if rest, ok := strings.CutPrefix(path, strings.TrimSuffix(filepath.ToSlash(dir), "/")+"/"); ok && len(rest) < len(best) {
			best = rest
		}
	}
	return strings.TrimSuffix(best, filepath.Ext(best))
}

// year is that of a date, or what the file name said.
func year(date string, scanned int) string {
	switch {
	case len(date) >= 4:
		return date[:4]
	case scanned > 0:
		return strconv.Itoa(scanned)
	}
	return ""
}

func seasonName(number int) string {
	if number == 0 {
		return "Specials"
	}
	return "Season " + strconv.Itoa(number)
}

func alternates(d *document, stored string, known ...string) error {
	var titles []string
	if err := json.Unmarshal([]byte(stored), &titles); err != nil {
		return err
	}
	for _, t := range titles {
		if !slices.ContainsFunc(known, func(k string) bool { return strings.EqualFold(k, t) }) {
			d.add(fAlternate, t)
		}
	}
	return nil
}

// sortTitle indexes a sort title that says more than the title does.
func sortTitle(d *document, title, sorted string) {
	d.sortText = strings.ToLower(sorted)
	if p := phrase(sorted); p != phrase(title) && p != withoutArticle(phrase(title)) {
		d.add(fSortTitle, sorted)
	}
}

// load reads the documents of the keys, or all of them.
func load(ctx context.Context, tx *sql.Tx, want keys, in contents) ([]*document, error) {
	// The keys, by what they name.
	var movies, shows, seasons, episodes, people keys
	if want != nil {
		movies, shows, seasons, episodes, people = keys{}, keys{}, keys{}, keys{}, keys{}
		for _, k := range want {
			switch {
			case strings.Contains(k, "/"):
				seasons = append(seasons, k)
			case strings.HasPrefix(k, "m_"):
				movies = append(movies, k)
			case strings.HasPrefix(k, "tv_"):
				shows = append(shows, k)
			case strings.HasPrefix(k, "ep_"):
				episodes = append(episodes, k)
			case strings.HasPrefix(k, "p_"):
				people = append(people, k)
			}
		}
	}
	directories := map[string][]string{}
	err := rows(ctx, tx, "SELECT id, directories FROM libraries", nil, func(scan func(...any) error) error {
		var id, dirs string
		if err := scan(&id, &dirs); err != nil {
			return err
		}
		var parsed []string
		err := json.Unmarshal([]byte(dirs), &parsed)
		directories[id] = parsed
		return err
	})
	if err != nil {
		return nil, err
	}

	var out []*document
	byKey := map[string]*document{}
	add := func(d *document) {
		out = append(out, d)
		byKey[d.key] = d
	}

	cond, args := movies.only("m.id")
	err = rows(ctx, tx, `SELECT m.id, m.title, m.sort_title, m.original_title, m.alternate_titles, m.tagline, m.overview,
		coalesce(m.release_date, ''), i.library_id, i.file_path, i.missing_since IS NULL, m.scan_year
		FROM movies m JOIN items i ON i.id = m.id WHERE `+cond, args, func(scan func(...any) error) error {
		d := &document{kind: typeMovie}
		var title, sorted, original, other, tagline, overview, path string
		var scanned int
		err := scan(&d.key, &title, &sorted, &original, &other, &tagline, &overview, &d.date, &d.library, &path, &d.present, &scanned)
		if err != nil {
			return err
		}
		d.title, d.subtitle = title, year(d.date, scanned)
		d.add(fTitle, title)
		sortTitle(d, title, sorted)
		if phrase(original) != phrase(title) {
			d.add(fOriginal, original)
		}
		if in.overviews {
			d.add(fTagline, tagline)
			d.add(fOverview, overview)
		}
		if in.paths {
			d.add(fPath, relative(directories[d.library], path))
		}
		add(d)
		return alternates(d, other, title, original)
	})
	if err != nil {
		return nil, err
	}

	cond, args = shows.only("s.id")
	err = rows(ctx, tx, `SELECT s.id, s.title, s.sort_title, s.alternate_titles, s.overview, coalesce(s.first_air_date, ''),
		s.library_id, EXISTS (SELECT 1 FROM episodes e JOIN items i ON i.id = e.id
			WHERE e.tv_show_id = s.id AND i.missing_since IS NULL), s.scan_year
		FROM tv_shows s WHERE `+cond, args, func(scan func(...any) error) error {
		d := &document{kind: typeShow}
		var title, sorted, other, overview string
		var scanned int
		if err := scan(&d.key, &title, &sorted, &other, &overview, &d.date, &d.library, &d.present, &scanned); err != nil {
			return err
		}
		d.title, d.subtitle = title, year(d.date, scanned)
		d.add(fTitle, title)
		sortTitle(d, title, sorted)
		if in.overviews {
			d.add(fOverview, overview)
		}
		add(d)
		return alternates(d, other, title)
	})
	if err != nil {
		return nil, err
	}

	cond, args = seasons.only("sn.tv_show_id || '/' || sn.season_number")
	err = rows(ctx, tx, `SELECT sn.tv_show_id, sn.season_number, sn.title, sn.overview, coalesce(sn.air_date, ''),
		s.library_id, s.title, EXISTS (SELECT 1 FROM episodes e JOIN items i ON i.id = e.id
			WHERE e.tv_show_id = sn.tv_show_id AND e.season_number = sn.season_number AND i.missing_since IS NULL)
		FROM seasons sn JOIN tv_shows s ON s.id = sn.tv_show_id WHERE `+cond, args, func(scan func(...any) error) error {
		d := &document{kind: typeSeason}
		var number int
		var title, overview, show string
		if err := scan(&d.show, &number, &title, &overview, &d.date, &d.library, &show, &d.present); err != nil {
			return err
		}
		d.key = d.show + "/" + strconv.Itoa(number)
		d.title, d.subtitle = title, show
		if d.title == "" {
			d.title = seasonName(number)
		}
		d.sortText = strings.ToLower(show) + " " + strconv.Itoa(1000+number)
		d.add(fSeasonTitle, seasonName(number))
		if phrase(title) != phrase(seasonName(number)) {
			d.add(fSeasonTitle, title)
		}
		if in.overviews {
			d.add(fOverview, overview)
		}
		add(d)
		return nil
	})
	if err != nil {
		return nil, err
	}

	cond, args = episodes.only("e.id")
	err = rows(ctx, tx, `SELECT e.id, e.tv_show_id, e.season_number, e.episode_number, e.title, e.overview,
		coalesce(e.air_date, ''), i.library_id, i.file_path, i.missing_since IS NULL, s.title
		FROM episodes e JOIN items i ON i.id = e.id JOIN tv_shows s ON s.id = e.tv_show_id WHERE `+cond, args,
		func(scan func(...any) error) error {
			d := &document{kind: typeEpisode}
			var season, episode int
			var title, overview, path, show string
			if err := scan(&d.key, &d.show, &season, &episode, &title, &overview, &d.date, &d.library, &path, &d.present, &show); err != nil {
				return err
			}
			d.title, d.subtitle = title, show+" · S"+strconv.Itoa(season)+"E"+strconv.Itoa(episode)
			if d.title == "" {
				d.title = "Episode " + strconv.Itoa(episode)
			}
			d.sortText = strings.ToLower(title)
			d.add(fEpisodeTitle, title)
			if in.overviews {
				d.add(fOverview, overview)
			}
			if in.paths {
				// The file's name alone: its directories name the show and season.
				d.add(fPath, relative([]string{filepath.Dir(path)}, path))
			}
			add(d)
			return nil
		})
	if err != nil {
		return nil, err
	}

	cond, args = people.only("p.id")
	err = rows(ctx, tx, "SELECT p.id, p.name, p.sort_name, p.known_for_department FROM people p WHERE "+cond, args,
		func(scan func(...any) error) error {
			d := &document{kind: typePerson, present: true}
			var sorted string
			if err := scan(&d.key, &d.title, &sorted, &d.subtitle); err != nil {
				return err
			}
			d.sortText = strings.ToLower(sorted)
			d.add(fName, d.title)
			add(d)
			return nil
		})
	if err != nil {
		return nil, err
	}

	if err := loadCredits(ctx, tx, want, byKey); err != nil {
		return nil, err
	}
	return out, loadImages(ctx, tx, out)
}

func loadCredits(ctx context.Context, tx *sql.Tx, want keys, docs map[string]*document) error {
	const query = `SELECT coalesce(item_id, tv_show_id || coalesce('/' || season_number, '')), person_id, credit_type FROM credits`
	cond, args := "", []any(nil)
	if want != nil {
		var items, shows []string
		for _, k := range want {
			if show, _, ok := strings.Cut(k, "/"); ok {
				shows = append(shows, show)
			} else if strings.HasPrefix(k, "tv_") {
				shows = append(shows, k)
			} else if !strings.HasPrefix(k, "p_") {
				items = append(items, k)
			}
		}
		cond = " WHERE item_id IN (SELECT value FROM json_each(?)) OR tv_show_id IN (SELECT value FROM json_each(?))"
		args = []any{list(items), list(shows)}
	}
	return rows(ctx, tx, query+cond, args, func(scan func(...any) error) error {
		var key, person string
		var kind int
		if err := scan(&key, &person, &kind); err != nil {
			return err
		}
		d := docs[key]
		if d == nil {
			return nil
		}
		i := slices.IndexFunc(d.credits, func(c credit) bool { return c.person == person })
		if i < 0 {
			i = len(d.credits)
			d.credits = append(d.credits, credit{person: person})
		}
		if kind == 1 {
			d.credits[i].cast = true
		} else {
			d.credits[i].crew = true
		}
		return nil
	})
}

// loadImages notes the picture of each document: a poster or a person's
// photograph, or an episode's still.
func loadImages(ctx context.Context, tx *sql.Tx, docs []*document) error {
	for batch := range slices.Chunk(docs, 500) {
		owners := make([]string, len(batch))
		for i, d := range batch {
			owners[i] = d.key
		}
		sets, err := images.Load(ctx, tx, owners, false)
		if err != nil {
			return err
		}
		for _, d := range batch {
			set := sets[d.key]
			var picture *fractalv1.Image
			if d.kind == typeEpisode {
				picture = set.GetStill()
			}
			if picture == nil {
				picture = set.GetPoster()
			}
			d.image = picture.GetPath()
		}
	}
	return nil
}
