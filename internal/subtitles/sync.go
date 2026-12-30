package subtitles

// The methods that set tracks against the transcript (spec sections 6.4 and
// 6.5): aligning them, by request or by themselves, and writing one from it.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/catalog"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/operation"
)

const (
	defaultLineLength, minLineLength, maxLineLength = 42, 16, 100
	defaultLines, maxLines                          = 2, 4

	// maxSearchWindow bounds how far apart a track and its video may be.
	maxSearchWindow = maxOffset
)

// AlignOptions say how a track is to be aligned. What is not set comes from
// the settings.
type AlignOptions struct {
	Apply         bool
	SearchWindow  time.Duration // 0 = twice the largest offset applied
	AllowRate     *bool
	MinConfidence *float64
}

// alignment is AlignOptions with the settings filled in.
type alignment struct {
	apply, adjustRate bool
	window, maxOffset time.Duration
	minConfidence     float64
	heard             []Heard
	heardLanguage     string
}

// transcript returns the item's transcript, which what is done here needs.
func (s *Service) transcript(ctx context.Context, item Item) (*fractalv1.TranscriptContent, error) {
	var (
		content *fractalv1.TranscriptContent
		err     error = apierr.NotFound("no transcripts are kept")
	)
	if s.o.Transcript != nil {
		content, err = s.o.Transcript(ctx, item.ID, item.Movie)
	}
	var e *apierr.Error
	if errors.As(err, &e) && e.Code == code.Code_NOT_FOUND {
		return nil, apierr.FailedPrecondition("the item has no transcript", &errdetails.PreconditionFailure_Violation{
			Type: "TRANSCRIPT_MISSING", Subject: strings.TrimPrefix(item.path(), "/v1/"),
			Description: "transcribe the item first, with its :transcribe method",
		})
	}
	return content, err
}

func (s *Service) alignment(o AlignOptions) (alignment, error) {
	settings := s.o.Settings.Current().GetSubtitles()
	a := alignment{
		apply: o.Apply, adjustRate: settings.GetAllowRateAdjustmentByDefault(),
		maxOffset: settings.GetMaxAutoOffset().AsDuration(), minConfidence: settings.GetMinAlignmentConfidence(),
		window: o.SearchWindow,
	}
	if o.AllowRate != nil {
		a.adjustRate = *o.AllowRate
	}
	if o.MinConfidence != nil {
		a.minConfidence = *o.MinConfidence
	}
	if math.IsNaN(a.minConfidence) || a.minConfidence < 0 || a.minConfidence > 1 {
		return a, apierr.InvalidField("minConfidence", "must be between 0 and 1")
	}
	switch {
	case a.window < 0 || a.window > maxSearchWindow:
		return a, apierr.InvalidField("searchWindow", "must be between 0 and 24 hours")
	case a.window == 0:
		// Wide enough that an offset too large to apply is still found.
		a.window = min(2*a.maxOffset, maxSearchWindow)
	}
	return a, nil
}

// prepare reads what aligning the tracks of an item needs.
func (s *Service) prepare(ctx context.Context, item Item, o AlignOptions) (alignment, error) {
	a, err := s.alignment(o)
	if err != nil {
		return a, err
	}
	content, err := s.transcript(ctx, item)
	if err != nil {
		return a, err
	}
	a.heard, a.heardLanguage = HeardIn(content), content.GetLanguageCode()
	return a, nil
}

// AutoAlign starts aligning one track. The operation's response is its
// AlignmentResult.
func (s *Service) AutoAlign(ctx context.Context, owner string, v catalog.Viewer, item Item, id string, o AlignOptions) (
	*fractalv1.Operation, error,
) {
	if _, err := check(ctx, s.db.Reader(), v, item); err != nil {
		return nil, internal(err)
	}
	t, err := load(ctx, s.db.Reader(), item.ID, id)
	if err != nil {
		return nil, internal(err)
	}
	if t.origin == int32(fractalv1.SubtitleTrack_GENERATED) {
		return nil, apierr.FailedPrecondition("a track written from the transcript is aligned by its making")
	}
	a, err := s.prepare(ctx, item, o)
	if err != nil {
		return nil, internal(err)
	}
	return s.startOne(ctx, owner, item.ID, id, a)
}

func (s *Service) startOne(ctx context.Context, owner, itemID, id string, a alignment) (*fractalv1.Operation, error) {
	return operation.Start(ctx, s.o.Operations, owner, &fractalv1.AlignSubtitlesMetadata{ItemId: itemID, TotalCount: 1},
		func(ctx context.Context, op *operation.Op[*fractalv1.AlignSubtitlesMetadata]) (*fractalv1.AlignmentResult, error) {
			result, err := s.alignTrack(ctx, itemID, id, a)
			if err != nil {
				return nil, internal(err)
			}
			op.Update(func(m *fractalv1.AlignSubtitlesMetadata) { m.ProcessedCount = 1 })
			return result, nil
		})
}

// eligible are the tracks of an item that aligning all of them takes: those
// not written from the transcript. By itself, the server also leaves alone what
// a person has set.
func (s *Service) eligible(ctx context.Context, itemID string, byItself bool) ([]string, error) {
	query := "SELECT id FROM subtitle_tracks WHERE item_id = ? AND origin != ?"
	args := []any{itemID, int32(fractalv1.SubtitleTrack_GENERATED)}
	if byItself {
		query += " AND sync_state != ?"
		args = append(args, int32(fractalv1.SubtitleTrack_MANUAL))
	}
	rows, err := s.db.Reader().QueryContext(ctx, query+" ORDER BY create_time, id", args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// AlignAll starts aligning every track of an item that can be.
func (s *Service) AlignAll(ctx context.Context, owner string, v catalog.Viewer, item Item, o AlignOptions) (
	*fractalv1.Operation, error,
) {
	if _, err := check(ctx, s.db.Reader(), v, item); err != nil {
		return nil, internal(err)
	}
	a, err := s.prepare(ctx, item, o)
	if err != nil {
		return nil, internal(err)
	}
	ids, err := s.eligible(ctx, item.ID, false)
	if err != nil {
		return nil, internal(err)
	}
	return s.startAll(ctx, owner, item.ID, ids, a)
}

func (s *Service) startAll(ctx context.Context, owner, itemID string, ids []string, a alignment) (*fractalv1.Operation, error) {
	return operation.Start(ctx, s.o.Operations, owner,
		&fractalv1.AlignSubtitlesMetadata{ItemId: itemID, TotalCount: int32(len(ids))},
		func(ctx context.Context, op *operation.Op[*fractalv1.AlignSubtitlesMetadata]) (*fractalv1.AlignSubtitlesResponse, error) {
			out := &fractalv1.AlignSubtitlesResponse{}
			for _, id := range ids {
				result, err := s.alignTrack(ctx, itemID, id, a)
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				// A track deleted meanwhile has no result; one that could not be
				// aligned says why.
				var e *apierr.Error
				if errors.As(err, &e) && e.Code == code.Code_NOT_FOUND {
					continue
				}
				if err != nil {
					s.o.Log.Warn("aligning a subtitle track", "track", id, "error", err)
					result = a.failed(err)
				}
				out.Alignments = append(out.Alignments, &fractalv1.SubtitleAlignment{SubtitleId: id, Result: result})
				op.Update(func(m *fractalv1.AlignSubtitlesMetadata) { m.ProcessedCount++ })
			}
			return out, nil
		})
}

// failed is the result of an alignment that could not be worked out. What went
// wrong inside the server is not said.
func (a alignment) failed(err error) *fractalv1.AlignmentResult {
	e := apierr.From(err)
	message := e.Message
	if e.Code == code.Code_INTERNAL {
		message = "the track could not be read"
	}
	return &fractalv1.AlignmentResult{
		RateFactor: 1, Offset: micros(0), TranscriptLanguageCode: a.heardLanguage, AlignTime: timestamppb.Now(),
		Error: &statuspb.Status{Code: int32(e.Code), Message: message},
	}
}

// refusal says why a result is not to be applied, or "".
func (a alignment) refusal(r *fractalv1.AlignmentResult) string {
	offset := r.Offset.AsDuration()
	switch {
	case r.Confidence < a.minConfidence:
		return fmt.Sprintf("confidence %.2f is below the minimum of %.2f", r.Confidence, a.minConfidence)
	case offset.Abs() > a.maxOffset:
		return fmt.Sprintf("an offset of %v is beyond the %v that is applied", offset.Round(time.Millisecond), a.maxOffset)
	}
	return ""
}

func (s *Service) setAligning(id string, by int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.aligning[id] += by; s.aligning[id] <= 0 {
		delete(s.aligning, id)
	}
}

// show marks a track that is being aligned so.
func (s *Service) show(out *fractalv1.SubtitleTrack) *fractalv1.SubtitleTrack {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.aligning[out.Id] > 0 {
		out.SyncState = fractalv1.SubtitleTrack_ALIGNMENT_PENDING
	}
	return out
}

// alignTrack works out where a track belongs and, if asked and sure enough,
// puts it there. Without apply nothing is written.
func (s *Service) alignTrack(ctx context.Context, itemID, id string, a alignment) (*fractalv1.AlignmentResult, error) {
	before, err := load(ctx, s.db.Reader(), itemID, id)
	if err != nil {
		return nil, err
	}
	if a.apply {
		s.setAligning(id, 1)
		defer s.setAligning(id, -1)
	}
	var result *fractalv1.AlignmentResult
	cues, err := s.cues(before)
	if err == nil {
		result = Align(cues, a.heard, a.window, a.adjustRate)
		result.TranscriptLanguageCode, result.AlignTime = a.heardLanguage, timestamppb.New(s.o.Now())
		result.NotAppliedReason = a.refusal(result)
	}
	if !a.apply {
		return result, err
	}

	record := result
	if err != nil {
		record = a.failed(err)
	}
	writeErr := s.db.Write(ctx, func(tx *sql.Tx) error {
		t, err := load(ctx, tx, itemID, id)
		if err != nil {
			return err
		}
		switch {
		case record.Error != nil:
			t.syncState = int32(fractalv1.SubtitleTrack_ALIGNMENT_FAILED)
		case t.timing() != before.timing() || t.syncState != before.syncState:
			record.NotAppliedReason = "the timing was changed while it was being aligned"
		case record.NotAppliedReason == "":
			record.Applied = true
			t.offset, t.rate, t.anchor = record.Offset.AsDuration().Microseconds(), record.RateFactor, 0
			t.syncState = int32(fractalv1.SubtitleTrack_AUTO_ALIGNED)
		case t.syncState == int32(fractalv1.SubtitleTrack_ALIGNMENT_FAILED):
			// It has an answer now: the state is what the timing says.
			t.syncState = int32(fractalv1.SubtitleTrack_UNADJUSTED)
			if t.offset != 0 || t.rate != 1 {
				t.syncState = int32(fractalv1.SubtitleTrack_MANUAL)
			}
		}
		encoded, err := proto.Marshal(record)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE subtitle_tracks SET last_alignment = ? WHERE id = ?", encoded, id); err != nil {
			return err
		}
		return save(ctx, tx, t, s.o.Now().UnixMicro())
	})
	if writeErr != nil {
		return nil, writeErr
	}
	s.o.Changed(ctx, []string{itemID})
	return result, err
}

// cues reads the cues of a track as its file has them.
func (s *Service) cues(t *track) ([]Cue, error) {
	data, err := os.ReadFile(s.file(t.id))
	if err != nil {
		return nil, err
	}
	parsed, err := Parse(data, t.language)
	if err != nil {
		return nil, err
	}
	return parsed.Cues, nil
}

// imported aligns tracks just read from the library's files, if the settings
// say to and their item has a transcript. It does not fail the import.
func (s *Service) imported(ctx context.Context, itemID string, ids []string) {
	settings := s.o.Settings.Current().GetSubtitles()
	if !settings.GetAutoAlignOnImport() || len(ids) == 0 || s.o.Transcript == nil {
		return
	}
	item, err := s.item(ctx, itemID)
	var a alignment
	if err == nil {
		a, err = s.prepare(ctx, item, AlignOptions{Apply: true})
	}
	var e *apierr.Error
	if errors.As(err, &e) && e.Code == code.Code_FAILED_PRECONDITION {
		return // nothing has been heard yet
	}
	if err != nil {
		s.o.Log.Warn("aligning imported subtitles", "item", item.ID, "error", err)
		return
	}
	for _, id := range ids {
		// One a person has set keeps its timing when its file changes.
		t, err := load(ctx, s.db.Reader(), item.ID, id)
		if err == nil && t.syncState != int32(fractalv1.SubtitleTrack_MANUAL) {
			_, err = s.alignTrack(ctx, item.ID, id, a)
		}
		if err != nil && ctx.Err() == nil {
			s.o.Log.Warn("aligning an imported subtitle track", "track", id, "error", err)
		}
	}
}

// item is the movie or episode of an ID, for the server's own work.
func (s *Service) item(ctx context.Context, id string) (Item, error) {
	found, err := catalog.LoadItem(ctx, s.db.Reader(), catalog.Everything, id)
	if err != nil {
		return Item{}, err
	}
	return Item{ID: id, Movie: found.Movie}, nil
}

// Transcribed aligns the tracks of an item whose transcript is new, if the
// settings say to.
func (s *Service) Transcribed(ctx context.Context, itemID string) {
	if !s.o.Settings.Current().GetSubtitles().GetAutoAlignOnTranscriptionComplete() {
		return
	}
	err := func() error {
		ids, err := s.eligible(ctx, itemID, true)
		if err != nil || len(ids) == 0 {
			return err
		}
		item, err := s.item(ctx, itemID)
		if err != nil {
			return err
		}
		a, err := s.prepare(ctx, item, AlignOptions{Apply: true})
		if err != nil {
			return err
		}
		_, err = s.startAll(ctx, "", itemID, ids, a)
		return err
	}()
	if err != nil {
		s.o.Log.Warn("aligning subtitles after transcription", "item", itemID, "error", err)
	}
}

// Generate writes a track from the item's transcript.
func (s *Service) Generate(ctx context.Context, v catalog.Viewer, item Item, req *fractalv1.GenerateSubtitlesFromTranscriptRequest) (
	*fractalv1.SubtitleTrack, error,
) {
	if _, err := check(ctx, s.db.Reader(), v, item); err != nil {
		return nil, internal(err)
	}
	title, err := labelText("displayLabel", req.DisplayLabel)
	if err != nil {
		return nil, err
	}
	width, lines := int(req.MaxLineLength), int(req.MaxLinesPerCue)
	if width == 0 {
		width = defaultLineLength
	}
	if lines == 0 {
		lines = defaultLines
	}
	if width < minLineLength || width > maxLineLength {
		return nil, apierr.InvalidField("maxLineLength", "must be between %d and %d", minLineLength, maxLineLength)
	}
	if lines < 1 || lines > maxLines {
		return nil, apierr.InvalidField("maxLinesPerCue", "must be between 1 and %d", maxLines)
	}
	content, err := s.transcript(ctx, item)
	if err != nil {
		return nil, internal(err)
	}
	heard, err := languageCode("languageCode", content.GetLanguageCode())
	if err != nil {
		heard = undetermined
	}
	lang := heard
	if req.LanguageCode != "" {
		if lang, err = languageCode("languageCode", req.LanguageCode); err != nil {
			return nil, err
		}
		if heard != undetermined && base(lang) != base(heard) {
			return nil, apierr.InvalidField("languageCode", "the transcript is in %s", heard)
		}
	}
	cues := CuesFrom(content, width, lines)
	if len(cues) == 0 {
		return nil, apierr.FailedPrecondition("the transcript has no speech in it")
	}
	data := WebVTT(cues, Timing{Rate: 1})
	parsed, err := Parse(data, lang)
	if err != nil {
		return nil, apierr.Internal(err)
	}
	if title == "" {
		title = label(lang, false, false) + " (auto-generated)"
	}
	t := &track{itemID: item.ID, language: lang, label: title, origin: int32(fractalv1.SubtitleTrack_GENERATED)}
	// It is the default only where there is nothing else in its language: a
	// machine's words do not outrank a person's.
	alone := func(tx *sql.Tx) (bool, error) {
		var n int
		err := tx.QueryRowContext(ctx, `SELECT count(*) FROM subtitle_tracks
			WHERE item_id = ? AND (language_code = ? OR language_code LIKE ?)`, item.ID, base(lang), base(lang)+"-%").Scan(&n)
		t.preset = n == 0
		return true, err
	}
	if err := s.add(ctx, t, parsed, data, alone); err != nil {
		return nil, internal(err)
	}
	s.o.Changed(ctx, []string{item.ID})
	return s.Get(ctx, v, item, t.id)
}

// base is a language tag without its script and region.
func base(lang string) string {
	b, _, _ := strings.Cut(lang, "-")
	return b
}
