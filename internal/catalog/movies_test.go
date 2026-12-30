package catalog

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/ringmaster217/fractal/internal/filter"
	"github.com/ringmaster217/fractal/internal/filter/filtertest"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
	"github.com/ringmaster217/fractal/internal/store/storetest"
)

type countingQuerier struct {
	store.Querier
	queries int
}

func (c *countingQuerier) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	c.queries++
	return c.Querier.QueryContext(ctx, query, args...)
}

func (c *countingQuerier) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	c.queries++
	return c.Querier.QueryRowContext(ctx, query, args...)
}

func TestListMoviesQueries(t *testing.T) {
	const movies = 5000
	db := storetest.Open(t)
	err := db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO libraries (id, display_name, content_type, directories, create_time, update_time)
			VALUES ('films', 'Films', 1, '[]', 1, 1)`); err != nil {
			return err
		}
		for i := range movies {
			id := fmt.Sprintf("m_%04d", i)
			row := itemRow{libraryID: "films", path: "/" + id, size: 1, mtime: 1, source: "{}", now: 1}
			if err := insertItem(t.Context(), tx, id, kindMovie, row); err != nil {
				return err
			}
			if _, err := tx.ExecContext(t.Context(), `INSERT INTO movies (id, scan_key, scan_title, title, sort_title)
				VALUES (?, ?, ?, ?, ?)`, id, id, id, id, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	order, err := MovieListSchema.Order("")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		viewer Viewer
		size   int
		view   fractalv1.CatalogView
		want   int // queries: the page, the count, the images, the renditions, the subtitles, the trickplay, the transcript, the markers, and the credits of FULL
	}{
		{Everything, 1, fractalv1.CatalogView_BASIC, 8},
		{Everything, 1000, fractalv1.CatalogView_BASIC, 8},
		{Viewer{LibraryIDs: []string{"films"}}, 1000, fractalv1.CatalogView_BASIC, 8},
		{Everything, 1000, fractalv1.CatalogView_FULL, 9},
		// And what the viewer has watched, in one more.
		{Viewer{UserID: "u_1"}, 1, fractalv1.CatalogView_BASIC, 9},
		{Viewer{UserID: "u_1"}, 1000, fractalv1.CatalogView_BASIC, 9},
	} {
		q := &countingQuerier{Querier: db.Reader()}
		rows, next, total, err := listMovies(t.Context(), q, test.viewer, ListQuery{Order: order, Size: test.size, View: test.view})
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != test.size || total != movies || next == nil || q.queries != test.want {
			t.Errorf("size %d: %d rows of %d, %d queries, want %d", test.size, len(rows), total, q.queries, test.want)
		}
	}
}

func TestSpecExamples(t *testing.T) {
	for resource, schema := range map[string]*filter.Schema{"movies": MovieListSchema, "batchMarkPlayed": bulkEpisodes} {
		for _, e := range filtertest.SpecExamples(t, resource) {
			if _, err := schema.Filter(e.Filter); err != nil {
				t.Errorf("%s: %v", e.Filter, err)
			}
		}
	}
}
