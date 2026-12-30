package catalog

// The trickplay of items (spec section 6.8). The transcode package writes the
// trickplay_sets table.

import (
	"context"
	"database/sql"
	"strconv"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

// trickplaySets reads the sets of items that have any. path is what the items
// are addressed by: "/v1/movies/" or "/v1/episodes/".
func trickplaySets(ctx context.Context, q store.Querier, path string, ids []string) (map[string]*fractalv1.TrickplayInfo, error) {
	type row struct {
		item, task                 string
		revision, interval, create int64
		set                        *fractalv1.TrickplaySet
	}
	rows, err := collect(ctx, q, `SELECT item_id, task_id, revision, interval_us, create_time, width, height, tile_columns,
		tile_rows, thumbnail_count, sheet_count, image_format, size_bytes FROM trickplay_sets
		WHERE item_id IN (SELECT value FROM json_each(?)) ORDER BY item_id, width`, []any{jsonList(ids)},
		func(sc store.Scanner) (row, error) {
			r := row{set: &fractalv1.TrickplaySet{}}
			s := r.set
			return r, sc.Scan(&r.item, &r.task, &r.revision, &r.interval, &r.create, &s.Width, &s.Height, &s.Columns, &s.Rows,
				&s.ThumbnailCount, &s.SheetCount, &s.ImageFormat, &s.SizeBytes)
		})
	if err != nil {
		return nil, err
	}
	out := map[string]*fractalv1.TrickplayInfo{}
	for _, r := range rows {
		info := out[r.item]
		if info == nil {
			info = &fractalv1.TrickplayInfo{CreateTime: timestamp(r.create), ProducedByTaskId: r.task}
			out[r.item] = info
		}
		base := path + r.item + "/trickplay/" + strconv.Itoa(int(r.set.Width))
		extension := ".jpg"
		if r.set.ImageFormat == "webp" {
			extension = ".webp"
		}
		r.set.Interval = durationpb.New(time.Duration(r.interval) * time.Microsecond)
		r.set.IndexPath = base + "/index.json"
		r.set.SheetPathTemplate = base + "/sheet-{index}" + extension + "?v=" + strconv.FormatInt(r.revision, 10)
		info.Sets = append(info.Sets, r.set)
	}
	return out, nil
}

// GetTrickplay returns the trickplay of an item the viewer may see, which has
// no sets if none have been made.
func (s *Service) GetTrickplay(ctx context.Context, v Viewer, itemID string, movie bool) (*fractalv1.TrickplayInfo, error) {
	return read(ctx, s, func(tx *sql.Tx) (*fractalv1.TrickplayInfo, error) {
		item, err := LoadItem(ctx, tx, v, itemID)
		if err != nil {
			return nil, err
		}
		path := "/v1/episodes/"
		if movie {
			path = "/v1/movies/"
		}
		switch {
		case item.Movie == movie:
		case movie:
			return nil, errMovieNotFound(itemID)
		default:
			return nil, errEpisodeNotFound(itemID)
		}
		sets, err := trickplaySets(ctx, tx, path, []string{itemID})
		if err != nil {
			return nil, err
		}
		if info := sets[itemID]; info != nil {
			return info, nil
		}
		return &fractalv1.TrickplayInfo{}, nil
	})
}
