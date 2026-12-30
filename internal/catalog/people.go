package catalog

// People and credits (spec section 4.3). A viewer limited to some libraries
// sees the people credited in them, and their credits there.

import (
	"context"
	"database/sql"

	"google.golang.org/protobuf/proto"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/catalog/images"
	"github.com/ringmaster217/fractal/internal/filter"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

// The stored credit types, those of PersonCredit.CreditType.
const (
	creditCast = 1
	creditCrew = 2
)

// castAndCrew is the cast and crew of one title.
type castAndCrew struct {
	cast []*fractalv1.CastMember
	crew []*fractalv1.CrewMember
}

const creditColumns = "c.credit_id, c.credit_type, c.character, c.job, c.department, c.credit_order, p.id, p.name"

// loadCredits groups the credits that where selects by the key each row scans
// into.
func loadCredits[K comparable](ctx context.Context, q store.Querier, key, where string, ids []string,
	dest func(*K) []any,
) (map[K]castAndCrew, error) {
	rows, err := q.QueryContext(ctx, "SELECT "+key+", "+creditColumns+
		" FROM credits c JOIN people p ON p.id = c.person_id WHERE "+where+
		" ORDER BY c.credit_type, c.credit_order, c.credit_id", jsonList(ids))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[K]castAndCrew{}
	for rows.Next() {
		var (
			k                              K
			creditID, character, job, dept string
			personID, name                 string
			kind, order                    int32
		)
		if err := rows.Scan(append(dest(&k), &creditID, &kind, &character, &job, &dept, &order, &personID, &name)...); err != nil {
			return nil, err
		}
		c := out[k]
		if kind == creditCast {
			c.cast = append(c.cast, &fractalv1.CastMember{
				PersonId: personID, Name: name, Character: character, Order: order, CreditId: creditID,
			})
		} else {
			c.crew = append(c.crew, &fractalv1.CrewMember{
				PersonId: personID, Name: name, Job: job, Department: dept, CreditId: creditID,
			})
		}
		out[k] = c
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = rows.Close()
	return out, addProfiles(ctx, q, out)
}

// addProfiles gives each cast and crew member their picture.
func addProfiles[K comparable](ctx context.Context, q store.Querier, credits map[K]castAndCrew) error {
	var people []string
	for _, c := range credits {
		for _, m := range c.cast {
			people = append(people, m.PersonId)
		}
		for _, m := range c.crew {
			people = append(people, m.PersonId)
		}
	}
	pictures, err := images.One(ctx, q, people)
	if err != nil {
		return err
	}
	for _, c := range credits {
		for _, m := range c.cast {
			m.ProfileImage = pictures[m.PersonId]
		}
		for _, m := range c.crew {
			m.ProfileImage = pictures[m.PersonId]
		}
	}
	return nil
}

// fillPeople adds the pictures of people.
func fillPeople(ctx context.Context, q store.Querier, people []*fractalv1.Person) error {
	ids := make([]string, len(people))
	for i, p := range people {
		ids[i] = p.Id
	}
	pictures, err := images.One(ctx, q, ids)
	if err != nil {
		return err
	}
	for _, p := range people {
		p.ProfileImage = pictures[p.Id]
	}
	return nil
}

func stringKey(k *string) []any { return []any{k} }

func itemCredits(ctx context.Context, q store.Querier, ids []string) (map[string]castAndCrew, error) {
	return loadCredits(ctx, q, "c.item_id", "c.item_id IN (SELECT value FROM json_each(?))", ids, stringKey)
}

func showCredits(ctx context.Context, q store.Querier, ids []string) (map[string]castAndCrew, error) {
	return loadCredits(ctx, q, "c.tv_show_id",
		"c.season_number IS NULL AND c.tv_show_id IN (SELECT value FROM json_each(?))", ids, stringKey)
}

func seasonCredits(ctx context.Context, q store.Querier, showIDs []string) (map[seasonKey]castAndCrew, error) {
	return loadCredits(ctx, q, "c.tv_show_id, c.season_number",
		"c.season_number IS NOT NULL AND c.tv_show_id IN (SELECT value FROM json_each(?))", showIDs,
		func(k *seasonKey) []any { return []any{&k.show, &k.number} })
}

// visibleCredits is the condition that c is a credit on a title the viewer may
// see.
func visibleCredits(v Viewer) filter.SQL {
	library := v.Libraries("i.library_id")
	if library.Text != "" {
		library.Text = " AND " + library.Text
	}
	text := "(EXISTS (SELECT 1 FROM items i WHERE i.id = c.item_id AND i.missing_since IS NULL" + library.Text + ")" +
		" OR EXISTS (SELECT 1 FROM episodes e JOIN items i ON i.id = e.id WHERE e.tv_show_id = c.tv_show_id" +
		" AND (c.season_number IS NULL OR e.season_number = c.season_number) AND i.missing_since IS NULL" + library.Text + "))"
	return filter.SQL{Text: text, Args: append(append([]any{}, library.Args...), library.Args...)}
}

// visiblePeople is the condition that p is someone the viewer may see: to one
// who sees every library, anyone.
func visiblePeople(v Viewer) filter.SQL {
	if len(v.LibraryIDs) == 0 {
		return filter.SQL{}
	}
	c := visibleCredits(v)
	return filter.SQL{Text: "EXISTS (SELECT 1 FROM credits c WHERE c.person_id = p.id AND " + c.Text + ")", Args: c.Args}
}

// personColumns selects a person; credit_count counts what ListPersonCredits
// would list.
func personColumns(v Viewer) filter.SQL {
	c := visibleCredits(v)
	return filter.SQL{
		Text: "p.id, p.name, p.sort_name, p.biography, p.birth_date, p.death_date, p.birth_place, p.known_for_department, " +
			"p.tmdb_id, p.imdb_id, p.create_time, p.update_time, " +
			"(SELECT count(*) FROM credits c WHERE c.person_id = p.id AND c.season_number IS NULL AND " + c.Text + ")",
		Args: c.Args,
	}
}

func scanPerson(sc store.Scanner) (*fractalv1.Person, error) {
	var (
		p               fractalv1.Person
		born, died      sql.NullString
		created, update int64
	)
	err := sc.Scan(&p.Id, &p.Name, &p.SortName, &p.Biography, &born, &died, &p.BirthPlace, &p.KnownForDepartment,
		&p.TmdbId, &p.ImdbId, &created, &update, &p.CreditCount)
	if err != nil {
		return nil, err
	}
	p.BirthDate, p.DeathDate = store.Date(born), store.Date(died)
	p.CreateTime, p.UpdateTime = timestamp(created), timestamp(update)
	return &p, nil
}

func errPersonNotFound(id string) error { return apierr.NotFound("person %q not found", id) }

func person(ctx context.Context, q store.Querier, v Viewer, id string) (*fractalv1.Person, error) {
	columns := personColumns(v)
	where := filter.And(filter.SQL{Text: "p.id = ?", Args: []any{id}}, visiblePeople(v))
	rows, err := collect(ctx, q, "SELECT "+columns.Text+" FROM people p WHERE "+where.Text,
		append(append([]any{}, columns.Args...), where.Args...), scanPerson)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errPersonNotFound(id)
	}
	return rows[0], fillPeople(ctx, q, rows)
}

// GetPerson returns someone that the viewer may see, or NOT_FOUND.
func (s *Service) GetPerson(ctx context.Context, v Viewer, id string) (*fractalv1.Person, error) {
	return read(ctx, s, func(tx *sql.Tx) (*fractalv1.Person, error) { return person(ctx, tx, v, id) })
}

// ListPeople returns a page of the people that the viewer may see.
func (s *Service) ListPeople(ctx context.Context, v Viewer, in ListQuery) (
	rows []*fractalv1.Person, next *filter.Cursor, total int, err error,
) {
	err = s.db.Read(ctx, func(tx *sql.Tx) error {
		rows, next, total, err = listPage(ctx, tx, store.Query{
			Select: personColumns(v),
			From:   filter.SQL{Text: "people p"},
			Where:  []filter.SQL{visiblePeople(v), in.Filter},
			Order:  in.Order,
		}, in.After, in.Size, scanPerson)
		if err != nil {
			return err
		}
		return fillPeople(ctx, tx, rows)
	})
	if err != nil {
		return nil, nil, 0, internal(err)
	}
	return rows, next, total, nil
}

type creditRow struct {
	credit       *fractalv1.PersonCredit
	item, showID string
	kind         int
}

func scanCredit(sc store.Scanner) (creditRow, error) {
	var (
		r          = creditRow{credit: &fractalv1.PersonCredit{}}
		item, show sql.NullString
		itemKind   sql.NullInt64
		kind       int32
	)
	c := r.credit
	if err := sc.Scan(&c.CreditId, &kind, &c.Character, &c.Job, &c.Department, &item, &show, &itemKind); err != nil {
		return r, err
	}
	c.CreditType = fractalv1.PersonCredit_CreditType(kind)
	r.item, r.showID, r.kind = item.String, show.String, int(itemKind.Int64)
	return r, nil
}

// ListPersonCredits returns a page of someone's parts in movies, shows and
// episodes, newest first. The parts of a season are those of its show.
func (s *Service) ListPersonCredits(ctx context.Context, v Viewer, id string, after filter.Cursor, size int) (
	out []*fractalv1.PersonCredit, next *filter.Cursor, total int, err error,
) {
	order, err := personCreditSchema.Order("")
	if err != nil {
		return nil, nil, 0, internal(err)
	}
	err = s.db.Read(ctx, func(tx *sql.Tx) error {
		if _, err := person(ctx, tx, v, id); err != nil {
			return err
		}
		rows, n, count, err := listPage(ctx, tx, store.Query{
			Select: filter.SQL{Text: "c.credit_id, c.credit_type, c.character, c.job, c.department, c.item_id, c.tv_show_id, i.kind"},
			From: filter.SQL{Text: "credits c LEFT JOIN items i ON i.id = c.item_id LEFT JOIN movies m ON m.id = c.item_id " +
				"LEFT JOIN episodes e ON e.id = c.item_id LEFT JOIN tv_shows s ON s.id = c.tv_show_id"},
			Where: []filter.SQL{
				{Text: "c.person_id = ? AND c.season_number IS NULL", Args: []any{id}},
				visibleCredits(v),
			},
			Order: order,
		}, after, size, scanCredit)
		if err != nil {
			return err
		}
		next, total = n, count

		var movieIDs, episodeIDs, showIDs []string
		for _, r := range rows {
			switch {
			case r.showID != "":
				showIDs = append(showIDs, r.showID)
			case r.kind == kindMovie:
				movieIDs = append(movieIDs, r.item)
			default:
				episodeIDs = append(episodeIDs, r.item)
			}
		}
		movies, err := loadMovies(ctx, tx, v, fractalv1.CatalogView_BASIC, movieIDs)
		if err != nil {
			return err
		}
		episodes, err := loadEpisodes(ctx, tx, v, fractalv1.CatalogView_BASIC, episodeIDs)
		if err != nil {
			return err
		}
		shows, err := loadShows(ctx, tx, v, fractalv1.CatalogView_BASIC, showIDs)
		if err != nil {
			return err
		}
		for _, r := range rows {
			c := proto.CloneOf(r.credit)
			switch {
			case r.showID != "":
				c.Item = &fractalv1.PersonCredit_TvShow{TvShow: shows[r.showID]}
			case r.kind == kindMovie:
				c.Item = &fractalv1.PersonCredit_Movie{Movie: movies[r.item]}
			default:
				c.Item = &fractalv1.PersonCredit_Episode{Episode: episodes[r.item]}
			}
			out = append(out, c)
		}
		return nil
	})
	if err != nil {
		return nil, nil, 0, internal(err)
	}
	return out, next, total, nil
}
