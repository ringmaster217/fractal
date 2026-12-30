// Package tmdb is a rate-limited client for the part of the TMDB API (version
// 3) that metadata lookup uses.
package tmdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultBaseURL is the API of themoviedb.org, and DefaultImageBaseURL where
// its pictures are.
const (
	DefaultBaseURL      = "https://api.themoviedb.org/3"
	DefaultImageBaseURL = "https://image.tmdb.org/t/p/original"
)

const (
	// DefaultInterval spaces requests, well within TMDB's limit.
	DefaultInterval = 50 * time.Millisecond
	attempts        = 5
	maxRetryAfter   = 30 * time.Second
	maxBody         = 16 << 20
)

// ErrNotFound is TMDB's answer for an ID it does not have.
var ErrNotFound = errors.New("tmdb: not found")

// ErrUnauthorized is TMDB refusing the key.
var ErrUnauthorized = errors.New("tmdb: the API key was refused")

// Client calls TMDB. Its errors never hold the key.
type Client struct {
	// Key returns the API key or read access token, "" if there is none.
	Key      func() string
	BaseURL  string        // "" = DefaultBaseURL
	ImageURL string        // "" = DefaultImageBaseURL
	HTTP     *http.Client  // nil = one with a timeout
	Interval time.Duration // between requests; 0 = DefaultInterval
	// Sleep waits or returns the context's error; tests replace it.
	Sleep func(context.Context, time.Duration) error

	mu   sync.Mutex
	next time.Time
}

var defaultHTTP = &http.Client{Timeout: 30 * time.Second}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Client) pause(ctx context.Context, d time.Duration) error {
	if c.Sleep != nil {
		return c.Sleep(ctx, d)
	}
	return sleep(ctx, d)
}

// turn waits for this request's place in the rate limit.
func (c *Client) turn(ctx context.Context) error {
	interval := c.Interval
	if interval == 0 {
		interval = DefaultInterval
	}
	c.mu.Lock()
	now := time.Now()
	at := c.next
	if at.Before(now) {
		at = now
	}
	c.next = at.Add(interval)
	c.mu.Unlock()
	if wait := at.Sub(now); wait > 0 {
		return sleep(ctx, wait)
	}
	return ctx.Err()
}

// get reads path into out, waiting out "429 Too Many Requests" and retrying
// what may pass.
func (c *Client) get(ctx context.Context, path string, query url.Values, out any) error {
	key := c.Key()
	if key == "" {
		return ErrUnauthorized
	}
	base := c.BaseURL
	if base == "" {
		base = DefaultBaseURL
	}
	if query == nil {
		query = url.Values{}
	}
	// A read access token is a JWT and goes in a header; a v3 key is a parameter.
	bearer := strings.Count(key, ".") == 2
	if !bearer {
		query.Set("api_key", key)
	}
	client := c.HTTP
	if client == nil {
		client = defaultHTTP
	}
	var last error
	for attempt := range attempts {
		if err := c.turn(ctx); err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(base, "/")+path+"?"+query.Encode(), nil)
		if err != nil {
			return fmt.Errorf("tmdb: %s: bad request", path)
		}
		req.Header.Set("Accept", "application/json")
		if bearer {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		wait := time.Duration(attempt+1) * time.Second
		resp, err := client.Do(req)
		if err != nil {
			// The URL, which the error names, may hold the key.
			var ue *url.Error
			if errors.As(err, &ue) {
				err = ue.Err
			}
			last = fmt.Errorf("tmdb: %s: %w", path, err)
		} else {
			status := resp.StatusCode
			if status == http.StatusOK {
				err = json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(out)
				_ = resp.Body.Close()
				if err != nil {
					return fmt.Errorf("tmdb: %s: %w", path, err)
				}
				return nil
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
			_ = resp.Body.Close()
			last = fmt.Errorf("tmdb: %s: %s", path, resp.Status)
			switch {
			case status == http.StatusNotFound:
				return ErrNotFound
			case status == http.StatusUnauthorized || status == http.StatusForbidden:
				return ErrUnauthorized
			case status == http.StatusTooManyRequests:
				if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s >= 0 {
					wait = min(time.Duration(s)*time.Second, maxRetryAfter)
				}
			case status < 500:
				return last
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempt < attempts-1 {
			if err := c.pause(ctx, wait); err != nil {
				return err
			}
		}
	}
	return last
}

// Image is the URL of the picture at a path TMDB gives, "" for none.
func (c *Client) Image(path string) string {
	if !strings.HasPrefix(path, "/") {
		return ""
	}
	base := c.ImageURL
	if base == "" {
		base = DefaultImageBaseURL
	}
	return strings.TrimSuffix(base, "/") + path
}

// Picture is one of the pictures TMDB has of a title.
type Picture struct {
	Path     string `json:"file_path"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	Language string `json:"iso_639_1"`
}

// Pictures are those of a title.
type Pictures struct {
	Posters   []Picture `json:"posters"`
	Backdrops []Picture `json:"backdrops"`
	Logos     []Picture `json:"logos"`
}

// imageLanguages asks for pictures in the language and those without words.
func imageLanguages(language string) string {
	lang, _, _ := strings.Cut(language, "-")
	switch lang {
	case "":
		return "en,null"
	case "en":
		return "en,null"
	}
	return lang + ",en,null"
}

func query(language string, kv ...string) url.Values {
	q := url.Values{}
	if language != "" {
		q.Set("language", language)
	}
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			q.Set(kv[i], kv[i+1])
		}
	}
	return q
}

func year(y int) string {
	if y <= 0 {
		return ""
	}
	return strconv.Itoa(y)
}

// Candidate is a search result.
type Candidate struct {
	ID            int64  `json:"id"`
	Title         string `json:"title"` // Name for shows
	OriginalTitle string `json:"original_title"`
	Name          string `json:"name"`
	OriginalName  string `json:"original_name"`
	ReleaseDate   string `json:"release_date"`
	FirstAirDate  string `json:"first_air_date"`
	VoteCount     int    `json:"vote_count"`
}

type searchResults struct {
	Results []Candidate `json:"results"`
}

// SearchMovies finds movies by title, released in y if it is not 0.
func (c *Client) SearchMovies(ctx context.Context, language, title string, y int) ([]Candidate, error) {
	var out searchResults
	err := c.get(ctx, "/search/movie", query(language, "query", title, "year", year(y), "include_adult", "false"), &out)
	return out.Results, err
}

// SearchShows finds shows by title, first aired in y if it is not 0.
func (c *Client) SearchShows(ctx context.Context, language, title string, y int) ([]Candidate, error) {
	var out searchResults
	err := c.get(ctx, "/search/tv", query(language, "query", title, "first_air_date_year", year(y), "include_adult", "false"), &out)
	return out.Results, err
}

// FindByIMDb returns the TMDB IDs of the movies with an IMDb ID.
func (c *Client) FindByIMDb(ctx context.Context, id string) ([]Candidate, error) {
	var out struct {
		Movies []Candidate `json:"movie_results"`
	}
	err := c.get(ctx, "/find/"+url.PathEscape(id), query("", "external_source", "imdb_id"), &out)
	return out.Movies, err
}

// Named is a genre, company or network.
type Named struct {
	Name string `json:"name"`
}

// CastCredit is a part in a movie or episode, or a show's aggregate.
type CastCredit struct {
	ID         int64  `json:"id"` // the person
	Name       string `json:"name"`
	Department string `json:"known_for_department"`
	Character  string `json:"character"`
	Order      int    `json:"order"`
	Roles      []struct {
		Character string `json:"character"`
	} `json:"roles"` // aggregate credits
	ProfilePath string `json:"profile_path"`
}

// CrewCredit is a job on a title.
type CrewCredit struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	KnownFor   string `json:"known_for_department"`
	Department string `json:"department"`
	Job        string `json:"job"`
	Jobs       []struct {
		Job string `json:"job"`
	} `json:"jobs"` // aggregate credits
	ProfilePath string `json:"profile_path"`
}

// Credits are the cast and crew of a title.
type Credits struct {
	Cast []CastCredit `json:"cast"`
	Crew []CrewCredit `json:"crew"`
}

// ExternalIDs name a title elsewhere.
type ExternalIDs struct {
	IMDbID string `json:"imdb_id"`
	TVDbID int64  `json:"tvdb_id"`
}

// AlternativeTitle is a title used in some country.
type AlternativeTitle struct {
	Country string `json:"iso_3166_1"`
	Title   string `json:"title"`
}

// Movie is the details of a movie.
type Movie struct {
	ID            int64    `json:"id"`
	Title         string   `json:"title"`
	OriginalTitle string   `json:"original_title"`
	Overview      string   `json:"overview"`
	Tagline       string   `json:"tagline"`
	ReleaseDate   string   `json:"release_date"`
	Runtime       int      `json:"runtime"` // minutes
	PosterPath    string   `json:"poster_path"`
	BackdropPath  string   `json:"backdrop_path"`
	Images        Pictures `json:"images"`
	Genres        []Named  `json:"genres"`
	Companies     []Named  `json:"production_companies"`
	Credits       Credits  `json:"credits"`
	ReleaseDates  struct {
		Results []struct {
			Country  string `json:"iso_3166_1"`
			Releases []struct {
				Certification string `json:"certification"`
			} `json:"release_dates"`
		} `json:"results"`
	} `json:"release_dates"`
	AlternativeTitles struct {
		Titles []AlternativeTitle `json:"titles"`
	} `json:"alternative_titles"`
	External ExternalIDs `json:"external_ids"`
}

// ContentRating is the certification in a country, or "".
func (m *Movie) ContentRating(country string) string {
	for _, r := range m.ReleaseDates.Results {
		if r.Country != country {
			continue
		}
		for _, d := range r.Releases {
			if d.Certification != "" {
				return d.Certification
			}
		}
	}
	return ""
}

// Movie reads a movie.
func (c *Client) Movie(ctx context.Context, language string, id int64) (*Movie, error) {
	out := &Movie{}
	err := c.get(ctx, "/movie/"+strconv.FormatInt(id, 10),
		query(language, "append_to_response", "credits,external_ids,release_dates,alternative_titles,images",
			"include_image_language", imageLanguages(language)), out)
	return out, err
}

// Show is the details of a show.
type Show struct {
	ID           int64    `json:"id"`
	Name         string   `json:"name"`
	OriginalName string   `json:"original_name"`
	Overview     string   `json:"overview"`
	FirstAirDate string   `json:"first_air_date"`
	LastAirDate  string   `json:"last_air_date"`
	Status       string   `json:"status"`
	PosterPath   string   `json:"poster_path"`
	BackdropPath string   `json:"backdrop_path"`
	Images       Pictures `json:"images"`
	Genres       []Named  `json:"genres"`
	Networks     []Named  `json:"networks"`
	CreatedBy    []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	} `json:"created_by"`
	Credits        Credits `json:"aggregate_credits"`
	ContentRatings struct {
		Results []struct {
			Country string `json:"iso_3166_1"`
			Rating  string `json:"rating"`
		} `json:"results"`
	} `json:"content_ratings"`
	AlternativeTitles struct {
		Results []AlternativeTitle `json:"results"`
	} `json:"alternative_titles"`
	External ExternalIDs `json:"external_ids"`
}

// ContentRating is the rating in a country, or "".
func (s *Show) ContentRating(country string) string {
	for _, r := range s.ContentRatings.Results {
		if r.Country == country {
			return r.Rating
		}
	}
	return ""
}

// Show reads a show.
func (c *Client) Show(ctx context.Context, language string, id int64) (*Show, error) {
	out := &Show{}
	err := c.get(ctx, "/tv/"+strconv.FormatInt(id, 10),
		query(language, "append_to_response", "aggregate_credits,external_ids,content_ratings,alternative_titles,images",
			"include_image_language", imageLanguages(language)), out)
	return out, err
}

// Episode is an episode as its season lists it.
type Episode struct {
	ID         int64        `json:"id"`
	Number     int          `json:"episode_number"`
	Name       string       `json:"name"`
	Overview   string       `json:"overview"`
	AirDate    string       `json:"air_date"`
	Runtime    int          `json:"runtime"`
	StillPath  string       `json:"still_path"`
	Crew       []CrewCredit `json:"crew"`
	GuestStars []CastCredit `json:"guest_stars"`
}

// Season is the details of a season.
type Season struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name"`
	Overview   string    `json:"overview"`
	AirDate    string    `json:"air_date"`
	PosterPath string    `json:"poster_path"`
	Episodes   []Episode `json:"episodes"`
	Credits    Credits   `json:"credits"`
}

// Season reads a season of a show.
func (c *Client) Season(ctx context.Context, language string, show int64, number int) (*Season, error) {
	out := &Season{}
	err := c.get(ctx, "/tv/"+strconv.FormatInt(show, 10)+"/season/"+strconv.Itoa(number),
		query(language, "append_to_response", "credits"), out)
	return out, err
}

// Person is the details of someone.
type Person struct {
	Biography  string `json:"biography"`
	Birthday   string `json:"birthday"`
	Deathday   string `json:"deathday"`
	BirthPlace string `json:"place_of_birth"`
	Department string `json:"known_for_department"`
	IMDbID     string `json:"imdb_id"`
	Profile    string `json:"profile_path"`
}

// Person reads a person.
func (c *Client) Person(ctx context.Context, language string, id int64) (*Person, error) {
	out := &Person{}
	err := c.get(ctx, "/person/"+strconv.FormatInt(id, 10), query(language), out)
	return out, err
}
