package delivery

// Trickplay delivery (spec sections 6.8 and 10.4): the index of a set, its
// sheets, and the image set it has in the manifest.

import (
	"context"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/api/codec"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// tileScheme is how DASH-IF says that a picture is tiles of thumbnails.
const tileScheme = "http://dashif.org/guidelines/thumbnail_tile"

// sheetSet is a row of trickplay_sets.
type sheetSet struct {
	width, height, columns, rows, count, sheets int32
	location, dir, format                       string
	revision, interval, size, created           int64
}

func (s sheetSet) sheet(index string) string {
	extension := ".jpg"
	if s.format == "webp" {
		extension = ".webp"
	}
	return "sheet-" + index + extension
}

// sheetSets are the sets of an item of a kind, the narrowest first.
func (s *Service) sheetSets(ctx context.Context, itemID string, movie bool) ([]sheetSet, error) {
	kind := 2
	if movie {
		kind = 1
	}
	rows, err := s.db.Reader().QueryContext(ctx, `SELECT t.width, t.height, t.tile_columns, t.tile_rows, t.thumbnail_count,
		t.sheet_count, t.storage_location_id, t.path, t.image_format, t.revision, t.interval_us, t.size_bytes, t.create_time
		FROM trickplay_sets t JOIN items i ON i.id = t.item_id
		WHERE t.item_id = ? AND i.kind = ? AND i.missing_since IS NULL ORDER BY t.width`, itemID, kind)
	if err != nil {
		return nil, apierr.Internal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []sheetSet
	for rows.Next() {
		var t sheetSet
		if err := rows.Scan(&t.width, &t.height, &t.columns, &t.rows, &t.count, &t.sheets, &t.location, &t.dir, &t.format,
			&t.revision, &t.interval, &t.size, &t.created); err != nil {
			return nil, apierr.Internal(err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, apierr.Internal(err)
	}
	return out, nil
}

func (s *Service) sheetSet(ctx context.Context, itemID string, movie bool, width string) (sheetSet, error) {
	sets, err := s.sheetSets(ctx, itemID, movie)
	if err != nil {
		return sheetSet{}, err
	}
	for _, t := range sets {
		if strconv.Itoa(int(t.width)) == width {
			return t, nil
		}
	}
	// A set is made by a task, never on request.
	return sheetSet{}, apierr.NotFound("no trickplay %q wide", width)
}

// TrickplayIndex is the index.json of one width, and when the set was made.
// query is what the sheets' URLs must carry besides the revision.
func (s *Service) TrickplayIndex(ctx context.Context, itemID string, movie bool, width string, query url.Values) (
	[]byte, time.Time, error,
) {
	t, err := s.sheetSet(ctx, itemID, movie, width)
	if err != nil {
		return nil, time.Time{}, err
	}
	out := &fractalv1.TrickplayIndex{
		Width: t.width, Height: t.height, Interval: durationpb.New(time.Duration(t.interval) * time.Microsecond),
		Columns: t.columns, Rows: t.rows, ThumbnailCount: t.count, SheetCount: t.sheets, Format: t.format,
	}
	for i := range t.sheets {
		out.Sheets = append(out.Sheets, Address(t.sheet(strconv.Itoa(int(i))), query, t.revision))
	}
	body, err := codec.Marshal(out, nil)
	if err != nil {
		return nil, time.Time{}, apierr.Internal(err)
	}
	return body, time.UnixMicro(t.created), nil
}

// OpenSheet opens a sheet of a set. extension is that of the URL, which must
// be the set's.
func (s *Service) OpenSheet(ctx context.Context, itemID string, movie bool, width, index, extension string) (*File, error) {
	t, err := s.sheetSet(ctx, itemID, movie, width)
	if err != nil {
		return nil, err
	}
	n, err := strconv.Atoi(index)
	name := t.sheet(index)
	if err != nil || n < 0 || n >= int(t.sheets) || strconv.Itoa(n) != index || path.Ext(name) != extension {
		return nil, apierr.NotFound("no such sheet")
	}
	f, err := s.openFile(ctx, rendition{location: t.location, dir: path.Clean(t.dir)}, width+"/"+name)
	if err != nil {
		return nil, err
	}
	f.Revision, f.ContentType = t.revision, "image/"+t.format
	return f, nil
}

// trickplaySets are the image sets of the manifest, and when the newest was
// made. length is how long the presentation is.
func (s *Service) trickplaySets(ctx context.Context, itemID string, movie bool, query url.Values, length time.Duration) (
	[]*AdaptationSet, time.Time, error,
) {
	sets, err := s.sheetSets(ctx, itemID, movie)
	if err != nil || len(sets) == 0 {
		return nil, time.Time{}, err
	}
	var (
		modified time.Time
		out      []*AdaptationSet
	)
	for _, t := range sets {
		// Relative to the manifest, which is in dash/.
		media := Address("../trickplay/"+strconv.Itoa(int(t.width))+"/"+t.sheet("$Number$"), query, t.revision)
		each := t.interval * int64(t.columns) * int64(t.rows)
		rep := &Representation{
			ID: "trickplay-" + strconv.Itoa(int(t.width)), Width: t.width * t.columns, Height: t.height * t.rows,
			Bandwidth:       max(int64(float64(t.size)*8/max(length.Seconds(), 1)), 1),
			Essential:       []Descriptor{{tileScheme, fmt.Sprintf("%dx%d", t.columns, t.rows)}},
			SegmentTemplate: &segmentTemplate{Timescale: timescale, Duration: each, Media: media, StartNumber: 0},
		}
		out = append(out, &AdaptationSet{ContentType: "image", MimeType: "image/" + t.format, Representations: []*Representation{rep}})
		if at := time.UnixMicro(t.created); at.After(modified) {
			modified = at
		}
	}
	return out, modified, nil
}
