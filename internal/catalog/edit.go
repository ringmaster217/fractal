package catalog

// Edits and deletions. An edit changes what is known of a title, never its
// file, and is allowed whether or not the title is locked: metadata_locked
// keeps a metadata lookup from writing over it. Deleting removes the catalog
// entry; the source file stays, and the next scan finds it again.

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/genproto/googleapis/type/date"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/api/codec"
	"github.com/ringmaster217/fractal/internal/catalog/images"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

// Limits on metadata.
const (
	maxName = 500
	maxText = 20000
	maxList = 100
)

var imdbID = regexp.MustCompile(`^(tt|nm)\d{5,12}$`)

// check gathers the first thing wrong with a resource's fields.
type check struct {
	prefix string // "movie."
	err    error
}

func (c *check) fail(field, format string, args ...any) {
	if c.err == nil {
		c.err = apierr.InvalidField(c.prefix+field, format, args...)
	}
}

// line trims a one-line value and limits its length.
func (c *check) line(field string, s *string) {
	*s = strings.TrimSpace(*s)
	if utf8.RuneCountInString(*s) > maxName || strings.ContainsFunc(*s, unicode.IsControl) {
		c.fail(field, "must be at most %d characters on one line", maxName)
	}
}

func (c *check) required(field string, s *string) {
	c.line(field, s)
	if *s == "" {
		c.fail(field, "is required")
	}
}

func (c *check) prose(field, s string) {
	if utf8.RuneCountInString(s) > maxText || strings.ContainsRune(s, 0) {
		c.fail(field, "must be at most %d characters", maxText)
	}
}

func (c *check) list(field string, values *[]string) {
	var out []string
	for _, v := range *values {
		c.line(field, &v)
		switch {
		case v == "":
			c.fail(field, "has an empty entry")
		case !slices.Contains(out, v):
			out = append(out, v)
		}
	}
	if len(out) > maxList {
		c.fail(field, "has more than %d entries", maxList)
	}
	*values = out
}

func (c *check) date(field string, d *date.Date) {
	if d == nil {
		return
	}
	s := store.DateString(d)
	if _, err := time.Parse(time.DateOnly, s.String); !s.Valid || err != nil || d.Year > 9999 || d.Year < 1 {
		c.fail(field, "needs a real year, month and day")
	}
}

func (c *check) notNegative(field string, v int64) {
	if v < 0 {
		c.fail(field, "must not be negative")
	}
}

func (c *check) imdb(field string, s *string) {
	c.line(field, s)
	if *s != "" && !imdbID.MatchString(*s) {
		c.fail(field, "is not an IMDb ID")
	}
}

// resort keeps a sort title that was derived from the title in step with it.
func resort(sortTitle *string, oldTitle, oldSort, newTitle string) {
	if *sortTitle == "" || (*sortTitle == oldSort && oldSort == SortTitle(oldTitle)) {
		*sortTitle = SortTitle(newTitle)
	}
}

// apply merges an update into a copy of the current resource.
func apply[T proto.Message](current, in T, mask *fieldmaskpb.FieldMask, etag, given string) (T, error) {
	next := proto.CloneOf(current)
	if err := codec.CheckETag(etag, given); err != nil {
		return next, err
	}
	_, err := codec.ApplyUpdate(next, in, mask)
	return next, err
}

func write[T any](ctx context.Context, s *Service, fn func(*sql.Tx) (T, error)) (T, error) {
	var out T
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = fn(tx)
		return err
	})
	if err != nil {
		var zero T
		return zero, internal(err)
	}
	return out, nil
}

func exec(ctx context.Context, tx *sql.Tx, query string, args ...any) error {
	_, err := tx.ExecContext(ctx, query, args...)
	return err
}

// UpdateMovie changes the fields of a movie that mask names.
func (s *Service) UpdateMovie(ctx context.Context, v Viewer, id string, in *fractalv1.Movie, mask *fieldmaskpb.FieldMask,
) (*fractalv1.Movie, error) {
	var libraryID string
	changed := false
	out, err := write(ctx, s, func(tx *sql.Tx) (*fractalv1.Movie, error) {
		cur, err := movie(ctx, tx, v, fractalv1.CatalogView_FULL, id)
		if err != nil {
			return nil, err
		}
		next, err := apply(cur, in, mask, cur.Etag, in.GetEtag())
		if err != nil {
			return nil, err
		}
		c := &check{prefix: "movie."}
		c.required("title", &next.Title)
		c.line("sortTitle", &next.SortTitle)
		resort(&next.SortTitle, cur.Title, cur.SortTitle, next.Title)
		c.line("originalTitle", &next.OriginalTitle)
		c.line("tagline", &next.Tagline)
		c.line("contentRating", &next.ContentRating)
		c.prose("overview", next.Overview)
		c.list("genres", &next.Genres)
		c.list("studios", &next.Studios)
		c.date("releaseDate", next.ReleaseDate)
		if next.Runtime != nil && (next.Runtime.CheckValid() != nil || next.Runtime.AsDuration() < 0) {
			c.fail("runtime", "must be a duration that is not negative")
		}
		c.notNegative("tmdbId", next.TmdbId)
		c.imdb("imdbId", &next.ImdbId)
		if c.err != nil {
			return nil, c.err
		}
		if proto.Equal(cur, next) {
			return cur, nil
		}
		genres, err := jsonStrings(next.Genres)
		if err != nil {
			return nil, err
		}
		studios, err := jsonStrings(next.Studios)
		if err != nil {
			return nil, err
		}
		if err := exec(ctx, tx, `UPDATE movies SET title = ?, sort_title = ?, original_title = ?, overview = ?, tagline = ?,
			release_date = ?, runtime = ?, genres = ?, studios = ?, content_rating = ?, tmdb_id = ?, imdb_id = ?,
			metadata_locked = ? WHERE id = ?`,
			next.Title, next.SortTitle, next.OriginalTitle, next.Overview, next.Tagline, store.DateString(next.ReleaseDate),
			store.DurationMicros(next.Runtime), genres, studios, next.ContentRating, next.TmdbId, next.ImdbId,
			next.MetadataLocked, id); err != nil {
			return nil, err
		}
		if err := s.touchItem(ctx, tx, id); err != nil {
			return nil, err
		}
		changed, libraryID = true, cur.Source.LibraryId
		return movie(ctx, tx, v, fractalv1.CatalogView_FULL, id)
	})
	if err == nil && changed {
		s.publishItem(ctx, fractalv1.Event_RESOURCE_UPDATED, libraryID, id)
	}
	return out, err
}

func (s *Service) touchItem(ctx context.Context, tx *sql.Tx, id string) error {
	return exec(ctx, tx, "UPDATE items SET revision = revision + 1, update_time = ? WHERE id = ?", s.now().UnixMicro(), id)
}

// DeleteMovie removes a movie from the catalog.
func (s *Service) DeleteMovie(ctx context.Context, v Viewer, id, etag string) error {
	var after func(context.Context)
	libraryID, err := write(ctx, s, func(tx *sql.Tx) (string, error) {
		cur, err := movie(ctx, tx, v, fractalv1.CatalogView_BASIC, id)
		if err != nil {
			return "", err
		}
		if err := codec.CheckETag(cur.Etag, etag); err != nil {
			return "", err
		}
		if after, err = s.deleteItems(ctx, tx, "SELECT id FROM items WHERE id = ?", id); err != nil {
			return "", err
		}
		return cur.Source.LibraryId, prunePeople(ctx, tx)
	})
	if err == nil {
		after(ctx)
		s.collectImages(ctx)
		s.publishDeleted(movieTopics(id), "Movie", id, libraryID)
	}
	return err
}

func libraryOfShow(ctx context.Context, tx *sql.Tx, showID string) (string, error) {
	var id string
	err := tx.QueryRowContext(ctx, "SELECT library_id FROM tv_shows WHERE id = ?", showID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errShowNotFound(showID)
	}
	return id, err
}

// UpdateTvShow changes the fields of a show that mask names.
func (s *Service) UpdateTvShow(ctx context.Context, v Viewer, id string, in *fractalv1.TvShow, mask *fieldmaskpb.FieldMask,
) (*fractalv1.TvShow, error) {
	var libraryID string
	changed := false
	out, err := write(ctx, s, func(tx *sql.Tx) (*fractalv1.TvShow, error) {
		cur, err := show(ctx, tx, v, fractalv1.CatalogView_FULL, id)
		if err != nil {
			return nil, err
		}
		next, err := apply(cur, in, mask, cur.Etag, in.GetEtag())
		if err != nil {
			return nil, err
		}
		c := &check{prefix: "tvShow."}
		c.required("title", &next.Title)
		c.line("sortTitle", &next.SortTitle)
		resort(&next.SortTitle, cur.Title, cur.SortTitle, next.Title)
		c.line("contentRating", &next.ContentRating)
		c.line("tvdbId", &next.TvdbId)
		c.prose("overview", next.Overview)
		c.list("genres", &next.Genres)
		c.list("networks", &next.Networks)
		c.date("firstAirDate", next.FirstAirDate)
		c.date("lastAirDate", next.LastAirDate)
		c.notNegative("tmdbId", next.TmdbId)
		if _, ok := fractalv1.TvShow_Status_name[int32(next.Status)]; !ok {
			c.fail("status", "is not a status")
		}
		if c.err != nil {
			return nil, c.err
		}
		if proto.Equal(cur, next) {
			return cur, nil
		}
		genres, err := jsonStrings(next.Genres)
		if err != nil {
			return nil, err
		}
		networks, err := jsonStrings(next.Networks)
		if err != nil {
			return nil, err
		}
		if err := exec(ctx, tx, `UPDATE tv_shows SET title = ?, sort_title = ?, overview = ?, first_air_date = ?, last_air_date = ?,
			status = ?, genres = ?, networks = ?, content_rating = ?, tmdb_id = ?, tvdb_id = ?, metadata_locked = ?,
			revision = revision + 1, update_time = ? WHERE id = ?`,
			next.Title, next.SortTitle, next.Overview, store.DateString(next.FirstAirDate), store.DateString(next.LastAirDate),
			int32(next.Status), genres, networks, next.ContentRating, next.TmdbId, next.TvdbId, next.MetadataLocked,
			s.now().UnixMicro(), id); err != nil {
			return nil, err
		}
		changed = true
		if libraryID, err = libraryOfShow(ctx, tx, id); err != nil {
			return nil, err
		}
		return show(ctx, tx, v, fractalv1.CatalogView_FULL, id)
	})
	if err == nil && changed {
		basic := proto.CloneOf(out)
		basic.Cast, basic.Crew, basic.UserState = nil, nil, nil // the editor's own
		s.publish(showTopics, fractalv1.Event_RESOURCE_UPDATED, "TvShow", id, libraryID, basic)
	}
	return out, err
}

// DeleteTvShow removes a show, its seasons and its episodes from the catalog.
func (s *Service) DeleteTvShow(ctx context.Context, v Viewer, id, etag string) error {
	var (
		episodes []string
		after    func(context.Context)
	)
	libraryID, err := write(ctx, s, func(tx *sql.Tx) (string, error) {
		cur, err := show(ctx, tx, v, fractalv1.CatalogView_BASIC, id)
		if err != nil {
			return "", err
		}
		if err := codec.CheckETag(cur.Etag, etag); err != nil {
			return "", err
		}
		libraryID, err := libraryOfShow(ctx, tx, id)
		if err != nil {
			return "", err
		}
		episodes, err = collect(ctx, tx, "SELECT id FROM episodes WHERE tv_show_id = ?", []any{id},
			func(sc store.Scanner) (string, error) {
				var episodeID string
				return episodeID, sc.Scan(&episodeID)
			})
		if err != nil {
			return "", err
		}
		// Items first: the show cascades to its episodes, not to their items.
		if after, err = s.deleteItems(ctx, tx, "SELECT id FROM episodes WHERE tv_show_id = ?", id); err != nil {
			return "", err
		}
		if err := exec(ctx, tx, "DELETE FROM tv_shows WHERE id = ?", id); err != nil {
			return "", err
		}
		return libraryID, prunePeople(ctx, tx)
	})
	if err == nil {
		after(ctx)
		s.collectImages(ctx)
		for _, episodeID := range episodes {
			s.publishDeleted(episodeTopics(episodeID), "Episode", episodeID, libraryID)
		}
		s.publishDeleted(showTopics, "TvShow", id, libraryID)
	}
	return err
}

// UpdateSeason changes the fields of a season that mask names.
func (s *Service) UpdateSeason(ctx context.Context, v Viewer, showID, id string, in *fractalv1.Season,
	mask *fieldmaskpb.FieldMask,
) (*fractalv1.Season, error) {
	var libraryID string
	changed := false
	out, err := write(ctx, s, func(tx *sql.Tx) (*fractalv1.Season, error) {
		cur, err := season(ctx, tx, v, fractalv1.CatalogView_FULL, showID, id)
		if err != nil {
			return nil, err
		}
		// The ID is output only here: it is the season number of the path.
		in := proto.CloneOf(in)
		in.Id = cur.Id
		next, err := apply(cur, in, mask, cur.Etag, in.GetEtag())
		if err != nil {
			return nil, err
		}
		c := &check{prefix: "season."}
		c.line("title", &next.Title)
		c.prose("overview", next.Overview)
		c.date("airDate", next.AirDate)
		c.notNegative("tmdbId", next.TmdbId)
		if c.err != nil {
			return nil, c.err
		}
		if proto.Equal(cur, next) {
			return cur, nil
		}
		if err := exec(ctx, tx, `UPDATE seasons SET title = ?, overview = ?, air_date = ?, tmdb_id = ?, metadata_locked = ?,
			revision = revision + 1, update_time = ? WHERE tv_show_id = ? AND season_number = ?`,
			next.Title, next.Overview, store.DateString(next.AirDate), next.TmdbId, next.MetadataLocked,
			s.now().UnixMicro(), showID, cur.SeasonNumber); err != nil {
			return nil, err
		}
		changed = true
		if libraryID, err = libraryOfShow(ctx, tx, showID); err != nil {
			return nil, err
		}
		return season(ctx, tx, v, fractalv1.CatalogView_FULL, showID, id)
	})
	if err == nil && changed {
		basic := proto.CloneOf(out)
		basic.Cast, basic.Crew, basic.UserState = nil, nil, nil // the editor's own
		s.publishSeason(libraryID, basic)
	}
	return out, err
}

// UpdateEpisode changes the fields of an episode that mask names.
func (s *Service) UpdateEpisode(ctx context.Context, v Viewer, showID, seasonID, id string, in *fractalv1.Episode,
	mask *fieldmaskpb.FieldMask,
) (*fractalv1.Episode, error) {
	var libraryID string
	changed := false
	out, err := write(ctx, s, func(tx *sql.Tx) (*fractalv1.Episode, error) {
		cur, err := episode(ctx, tx, v, fractalv1.CatalogView_FULL, showID, seasonID, id)
		if err != nil {
			return nil, err
		}
		next, err := apply(cur, in, mask, cur.Etag, in.GetEtag())
		if err != nil {
			return nil, err
		}
		c := &check{prefix: "episode."}
		c.line("title", &next.Title)
		c.prose("overview", next.Overview)
		c.date("airDate", next.AirDate)
		if next.Runtime != nil && (next.Runtime.CheckValid() != nil || next.Runtime.AsDuration() < 0) {
			c.fail("runtime", "must be a duration that is not negative")
		}
		c.notNegative("tmdbId", next.TmdbId)
		c.notNegative("episodeNumber", int64(next.EpisodeNumber))
		if next.EndEpisodeNumber != 0 && next.EndEpisodeNumber < next.EpisodeNumber {
			c.fail("endEpisodeNumber", "must be 0 or at least episodeNumber")
		}
		if c.err != nil {
			return nil, c.err
		}
		if proto.Equal(cur, next) {
			return cur, nil
		}
		if err := exec(ctx, tx, `UPDATE episodes SET episode_number = ?, end_episode_number = ?, title = ?, overview = ?,
			air_date = ?, runtime = ?, tmdb_id = ?, metadata_locked = ? WHERE id = ?`,
			next.EpisodeNumber, next.EndEpisodeNumber, next.Title, next.Overview, store.DateString(next.AirDate),
			store.DurationMicros(next.Runtime), next.TmdbId, next.MetadataLocked, id); err != nil {
			return nil, err
		}
		if err := s.touchItem(ctx, tx, id); err != nil {
			return nil, err
		}
		changed, libraryID = true, cur.Source.LibraryId
		return episode(ctx, tx, v, fractalv1.CatalogView_FULL, showID, seasonID, id)
	})
	if err == nil && changed {
		s.publishItem(ctx, fractalv1.Event_RESOURCE_UPDATED, libraryID, id)
	}
	return out, err
}

// DeleteEpisode removes an episode from the catalog.
func (s *Service) DeleteEpisode(ctx context.Context, v Viewer, showID, seasonID, id, etag string) error {
	var (
		libraryID string
		after     func(context.Context)
	)
	_, err := write(ctx, s, func(tx *sql.Tx) (struct{}, error) {
		cur, err := episode(ctx, tx, v, fractalv1.CatalogView_BASIC, showID, seasonID, id)
		if err != nil {
			return struct{}{}, err
		}
		if err := codec.CheckETag(cur.Etag, etag); err != nil {
			return struct{}{}, err
		}
		libraryID = cur.Source.LibraryId
		if after, err = s.deleteItems(ctx, tx, "SELECT id FROM items WHERE id = ?", id); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, prunePeople(ctx, tx)
	})
	if err == nil {
		after(ctx)
		s.collectImages(ctx)
		s.publishDeleted(episodeTopics(id), "Episode", id, libraryID)
	}
	return err
}

// UpdatePerson changes the fields of a person that mask names. Their picture is
// not set here.
func (s *Service) UpdatePerson(ctx context.Context, v Viewer, id string, in *fractalv1.Person, mask *fieldmaskpb.FieldMask,
) (*fractalv1.Person, error) {
	return write(ctx, s, func(tx *sql.Tx) (*fractalv1.Person, error) {
		cur, err := person(ctx, tx, v, id)
		if err != nil {
			return nil, err
		}
		next, err := apply(cur, in, mask, "", "")
		if err != nil {
			return nil, err
		}
		c := &check{prefix: "person."}
		if !proto.Equal(cur.ProfileImage, next.ProfileImage) {
			c.fail("profileImage", "cannot be set here")
		}
		c.required("name", &next.Name)
		c.line("sortName", &next.SortName)
		if next.SortName == "" {
			next.SortName = next.Name
		}
		c.prose("biography", next.Biography)
		c.line("birthPlace", &next.BirthPlace)
		c.line("knownForDepartment", &next.KnownForDepartment)
		c.date("birthDate", next.BirthDate)
		c.date("deathDate", next.DeathDate)
		c.notNegative("tmdbId", next.TmdbId)
		c.imdb("imdbId", &next.ImdbId)
		if c.err != nil {
			return nil, c.err
		}
		if proto.Equal(cur, next) {
			return cur, nil
		}
		if err := exec(ctx, tx, `UPDATE people SET name = ?, sort_name = ?, biography = ?, birth_date = ?, death_date = ?,
			birth_place = ?, known_for_department = ?, tmdb_id = ?, imdb_id = ?, update_time = ? WHERE id = ?`,
			next.Name, next.SortName, next.Biography, store.DateString(next.BirthDate), store.DateString(next.DeathDate),
			next.BirthPlace, next.KnownForDepartment, next.TmdbId, next.ImdbId, s.now().UnixMicro(), id); err != nil {
			return nil, err
		}
		return person(ctx, tx, v, id)
	})
}

// The types of image each kind of title has.
var (
	titleImages   = []fractalv1.Image_Type{fractalv1.Image_POSTER, fractalv1.Image_BACKDROP, fractalv1.Image_LOGO, fractalv1.Image_BANNER}
	seasonImages  = []fractalv1.Image_Type{fractalv1.Image_POSTER, fractalv1.Image_BACKDROP, fractalv1.Image_BANNER}
	episodeImages = []fractalv1.Image_Type{fractalv1.Image_STILL}
)

// imageChange checks what SetImage was asked for and reads any upload, before
// the transaction, which should not wait for the decoding.
func (s *Service) imageChange(req *fractalv1.SetImageRequest, allowed []fractalv1.Image_Type) (*images.Upload, error) {
	if s.images == nil {
		return nil, apierr.FailedPrecondition("images are not stored")
	}
	if !slices.Contains(allowed, req.Type) {
		return nil, apierr.InvalidField("type", "must be one of %v", allowed)
	}
	if _, ok := req.Source.(*fractalv1.SetImageRequest_Content); !ok {
		return nil, nil
	}
	upload, err := images.Prepare(req.GetContent(), 0)
	if err != nil {
		return nil, apierr.InvalidField("content", "%s", err)
	}
	return upload, nil
}

func (s *Service) selectImage(ctx context.Context, tx *sql.Tx, owner string, req *fractalv1.SetImageRequest, upload *images.Upload) error {
	err := s.images.Select(ctx, tx, owner, req.Type, req.GetImageId(), upload)
	if errors.Is(err, images.ErrNotFound) {
		return apierr.InvalidField("imageId", "is not an image of this title")
	}
	return err
}

// collectImages drops the pictures that a change left unused.
func (s *Service) collectImages(ctx context.Context) {
	if s.images == nil {
		return
	}
	if err := s.images.Collect(context.WithoutCancel(ctx)); err != nil {
		s.log.Warn("removing unused images", "error", err)
	}
}

// SetMovieImage chooses, uploads or removes an image of a movie.
func (s *Service) SetMovieImage(ctx context.Context, v Viewer, id string, req *fractalv1.SetImageRequest) (*fractalv1.Movie, error) {
	upload, err := s.imageChange(req, titleImages)
	if err != nil {
		return nil, err
	}
	out, err := write(ctx, s, func(tx *sql.Tx) (*fractalv1.Movie, error) {
		if _, err := movie(ctx, tx, v, fractalv1.CatalogView_BASIC, id); err != nil {
			return nil, err
		}
		if err := s.selectImage(ctx, tx, id, req, upload); err != nil {
			return nil, err
		}
		if err := s.touchItem(ctx, tx, id); err != nil {
			return nil, err
		}
		return movie(ctx, tx, v, fractalv1.CatalogView_FULL, id)
	})
	if err != nil {
		return nil, err
	}
	s.collectImages(ctx)
	s.publishItem(ctx, fractalv1.Event_RESOURCE_UPDATED, out.Source.LibraryId, id)
	return out, nil
}

// SetEpisodeImage chooses, uploads or removes the still of an episode.
func (s *Service) SetEpisodeImage(ctx context.Context, v Viewer, showID, seasonID, id string, req *fractalv1.SetImageRequest,
) (*fractalv1.Episode, error) {
	upload, err := s.imageChange(req, episodeImages)
	if err != nil {
		return nil, err
	}
	out, err := write(ctx, s, func(tx *sql.Tx) (*fractalv1.Episode, error) {
		if _, err := episode(ctx, tx, v, fractalv1.CatalogView_BASIC, showID, seasonID, id); err != nil {
			return nil, err
		}
		if err := s.selectImage(ctx, tx, id, req, upload); err != nil {
			return nil, err
		}
		if err := s.touchItem(ctx, tx, id); err != nil {
			return nil, err
		}
		return episode(ctx, tx, v, fractalv1.CatalogView_FULL, showID, seasonID, id)
	})
	if err != nil {
		return nil, err
	}
	s.collectImages(ctx)
	s.publishItem(ctx, fractalv1.Event_RESOURCE_UPDATED, out.Source.LibraryId, id)
	return out, nil
}

// SetTvShowImage chooses, uploads or removes an image of a show.
func (s *Service) SetTvShowImage(ctx context.Context, v Viewer, id string, req *fractalv1.SetImageRequest) (*fractalv1.TvShow, error) {
	upload, err := s.imageChange(req, titleImages)
	if err != nil {
		return nil, err
	}
	var libraryID string
	out, err := write(ctx, s, func(tx *sql.Tx) (*fractalv1.TvShow, error) {
		if _, err := show(ctx, tx, v, fractalv1.CatalogView_BASIC, id); err != nil {
			return nil, err
		}
		if err := s.selectImage(ctx, tx, id, req, upload); err != nil {
			return nil, err
		}
		if err := exec(ctx, tx, "UPDATE tv_shows SET revision = revision + 1, update_time = ? WHERE id = ?", s.now().UnixMicro(), id); err != nil {
			return nil, err
		}
		var err error
		if libraryID, err = libraryOfShow(ctx, tx, id); err != nil {
			return nil, err
		}
		return show(ctx, tx, v, fractalv1.CatalogView_FULL, id)
	})
	if err != nil {
		return nil, err
	}
	s.collectImages(ctx)
	s.publishShow(ctx, libraryID, id)
	return out, nil
}

// SetSeasonImage chooses, uploads or removes an image of a season.
func (s *Service) SetSeasonImage(ctx context.Context, v Viewer, showID, id string, req *fractalv1.SetImageRequest,
) (*fractalv1.Season, error) {
	upload, err := s.imageChange(req, seasonImages)
	if err != nil {
		return nil, err
	}
	var libraryID string
	out, err := write(ctx, s, func(tx *sql.Tx) (*fractalv1.Season, error) {
		cur, err := season(ctx, tx, v, fractalv1.CatalogView_BASIC, showID, id)
		if err != nil {
			return nil, err
		}
		if err := s.selectImage(ctx, tx, showID+"/"+cur.Id, req, upload); err != nil {
			return nil, err
		}
		if err := exec(ctx, tx, "UPDATE seasons SET revision = revision + 1, update_time = ? WHERE tv_show_id = ? AND season_number = ?",
			s.now().UnixMicro(), showID, cur.SeasonNumber); err != nil {
			return nil, err
		}
		if libraryID, err = libraryOfShow(ctx, tx, showID); err != nil {
			return nil, err
		}
		return season(ctx, tx, v, fractalv1.CatalogView_FULL, showID, id)
	})
	if err != nil {
		return nil, err
	}
	s.collectImages(ctx)
	basic := proto.CloneOf(out)
	basic.Cast, basic.Crew, basic.UserState = nil, nil, nil // the editor's own
	if basic.Images != nil {
		basic.Images.Alternates = nil
	}
	s.publishSeason(libraryID, basic)
	return out, nil
}
