package delivery

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"path"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// maxTranscript is the largest transcript read.
const maxTranscript = 64 << 20

// Transcript reads the transcript of a movie, or of an episode, and says when
// it was made. An item with none is NOT_FOUND.
func (s *Service) Transcript(ctx context.Context, itemID string, movie bool) (*fractalv1.TranscriptContent, time.Time, error) {
	kind := 2
	if movie {
		kind = 1
	}
	var (
		location, dir     string
		revision, created int64
	)
	err := s.db.Reader().QueryRowContext(ctx, `SELECT t.storage_location_id, t.path, t.revision, t.create_time
		FROM transcripts t JOIN items i ON i.id = t.item_id WHERE t.item_id = ? AND i.kind = ? AND i.missing_since IS NULL`,
		itemID, kind).Scan(&location, &dir, &revision, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, time.Time{}, apierr.NotFound("item %q has no transcript", itemID)
	}
	if err != nil {
		return nil, time.Time{}, apierr.Internal(err)
	}
	f, err := s.openFile(ctx, rendition{location: location, dir: path.Clean(dir)}, "transcript.json")
	if err != nil {
		return nil, time.Time{}, internal(err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxTranscript))
	if err != nil {
		return nil, time.Time{}, apierr.Internal(err)
	}
	out := &fractalv1.TranscriptContent{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(data, out); err != nil {
		return nil, time.Time{}, apierr.Internal(err)
	}
	return out, time.UnixMicro(created), nil
}
