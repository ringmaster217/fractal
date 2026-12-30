package markers

// What detection writes (spec section 6.7.1): the markers that a task found in
// one file, those its chapters name, and the intros and recaps that the
// episodes of a season share.

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/catalog"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

const (
	// maxFound and maxPrint bound what a completion may hold.
	maxFound = 100
	maxPrint = 1 << 20
	// partners is how many episodes one is compared with.
	partners = 4
)

// candidate is a marker that detection would have.
type candidate struct {
	start, end time.Duration
	confidence float64
}

// written says what writing markers came to.
type written struct {
	changed       bool
	created       int
	skippedManual int
}

func (w *written) add(o written) {
	w.changed = w.changed || o.changed
	w.created += o.created
	w.skippedManual += o.skippedManual
}

// write makes the markers of one type and source of an item those given. What
// a person made or deleted stands.
func (s *Service) write(ctx context.Context, tx *sql.Tx, itemID string, kind fractalv1.Marker_Type, source fractalv1.Marker_Source,
	taskID string, found []candidate,
) (written, error) {
	var out written
	rows, err := tx.QueryContext(ctx, "SELECT "+columns+" FROM "+tables+" WHERE m.item_id = ? AND m.type = ? ORDER BY m.start_us, m.id",
		itemID, int32(kind))
	if err != nil {
		return out, err
	}
	var have []*marker
	above := false
	for rows.Next() {
		m, err := scanMarker(rows)
		if err != nil {
			return out, errors.Join(err, rows.Close())
		}
		switch m.source {
		case int32(source):
			have = append(have, m)
		case int32(fractalv1.Marker_MANUAL):
			if len(found) > 0 {
				out.skippedManual = 1
			}
			return out, rows.Close()
		case int32(fractalv1.Marker_CHAPTER_DERIVED):
			above = true
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return out, err
	}
	// What the chapters say is taken over what was detected.
	if above && source == fractalv1.Marker_DETECTED {
		found = nil
	}

	var dismissed []candidate
	gone, err := tx.QueryContext(ctx, "SELECT start_us, end_us FROM dismissed_markers WHERE item_id = ? AND type = ?",
		itemID, int32(kind))
	if err != nil {
		return out, err
	}
	for gone.Next() {
		var start, end int64
		if err := gone.Scan(&start, &end); err != nil {
			return out, errors.Join(err, gone.Close())
		}
		dismissed = append(dismissed, candidate{start: time.Duration(start) * time.Microsecond, end: time.Duration(end) * time.Microsecond})
	}
	if err := errors.Join(gone.Err(), gone.Close()); err != nil {
		return out, err
	}
	found = slices.DeleteFunc(slices.Clone(found), func(c candidate) bool {
		return slices.ContainsFunc(dismissed, func(d candidate) bool { return same(c, d) })
	})

	now := s.o.Now().UnixMicro()
	for i, c := range found {
		m := &marker{itemID: itemID, kind: int32(kind), source: int32(source), taskID: taskID, enabled: true,
			start: c.start.Microseconds(), end: c.end.Microseconds(), confidence: c.confidence}
		if i >= len(have) {
			if err := insert(ctx, tx, m, now); err != nil {
				return out, err
			}
			out.changed = true
			out.created++
			continue
		}
		old := have[i]
		if old.start == m.start && old.end == m.end && old.confidence == m.confidence {
			continue
		}
		m.id, m.enabled, m.skipTo = old.id, old.enabled, old.skipTo
		if err := save(ctx, tx, m, now); err != nil {
			return out, err
		}
		out.changed = true
	}
	for _, old := range have[min(len(found), len(have)):] {
		if _, err := tx.ExecContext(ctx, "DELETE FROM markers WHERE id = ?", old.id); err != nil {
			return out, err
		}
		out.changed = true
	}
	return out, nil
}

// same reports whether two ranges are mostly one another.
func same(a, b candidate) bool {
	shared := min(a.end, b.end) - max(a.start, b.start)
	return shared*2 > min(a.end-a.start, b.end-b.start)
}

// The titles of chapters that say what they hold.
var chapterTitles = []struct {
	kind  fractalv1.Marker_Type
	title *regexp.Regexp
}{
	{fractalv1.Marker_INTRO, regexp.MustCompile(`^(intro|introduction|opening|opening (credits|theme|titles)|op|title sequence|main titles?)$`)},
	{fractalv1.Marker_RECAP, regexp.MustCompile(`^(recap|previously( on\b.*)?)$`)},
	{fractalv1.Marker_CREDITS, regexp.MustCompile(`^(credits|end credits|closing credits|ending|ending (credits|theme)|outro|ed)$`)},
	{fractalv1.Marker_PREVIEW, regexp.MustCompile(`^(preview|next (episode|time)( preview)?|next on\b.*)$`)},
}

var chapterTypes = []fractalv1.Marker_Type{
	fractalv1.Marker_INTRO, fractalv1.Marker_RECAP, fractalv1.Marker_CREDITS, fractalv1.Marker_PREVIEW,
}

// fromChapters are the markers that the chapters of a file name.
func fromChapters(source *fractalv1.MediaSource, settings *fractalv1.MarkerSettings) map[fractalv1.Marker_Type][]candidate {
	out := map[fractalv1.Marker_Type][]candidate{}
	duration := source.GetDuration().AsDuration()
	for _, c := range source.GetChapters() {
		title := strings.ToLower(strings.Join(strings.Fields(c.Title), " "))
		start, end := c.StartTime.AsDuration(), c.EndTime.AsDuration()
		if duration > 0 {
			end = min(end, duration)
		}
		if start < 0 || end <= start {
			continue
		}
		for _, t := range chapterTitles {
			if !t.title.MatchString(title) {
				continue
			}
			// A first chapter called "Introduction" may be most of an episode.
			if limit := settings.GetMaxIntroDuration().AsDuration(); t.kind == fractalv1.Marker_INTRO && limit > 0 && end-start > limit {
				continue
			}
			out[t.kind] = append(out[t.kind], candidate{start: start, end: end})
		}
	}
	return out
}

// sync makes an item's chapter-derived markers those its chapters name.
func (s *Service) sync(ctx context.Context, tx *sql.Tx, itemID string, source *fractalv1.MediaSource) (written, error) {
	var out written
	settings := s.o.Settings.Current().GetMarkers()
	if !settings.GetDeriveFromChapters() {
		return out, nil
	}
	found := fromChapters(source, settings)
	for _, kind := range chapterTypes {
		w, err := s.write(ctx, tx, itemID, kind, fractalv1.Marker_CHAPTER_DERIVED, "", found[kind])
		if err != nil {
			return out, err
		}
		out.add(w)
	}
	return out, nil
}

// Scanned is a catalog.ScannedFunc: it derives markers from the chapters of a
// library's files.
func (s *Service) Scanned(ctx context.Context, scan catalog.Scanned) error {
	if !s.o.Settings.Current().GetMarkers().GetDeriveFromChapters() {
		return nil
	}
	type chaptered struct {
		id     string
		source string
	}
	rows, err := s.db.Reader().QueryContext(ctx, `SELECT id, source FROM items i WHERE library_id = ? AND missing_since IS NULL
		AND (json_array_length(source, '$.chapters') > 0
			OR EXISTS (SELECT 1 FROM markers m WHERE m.item_id = i.id AND m.source = ?))`,
		scan.LibraryID, int32(fractalv1.Marker_CHAPTER_DERIVED))
	if err != nil {
		return err
	}
	var found []chaptered
	for rows.Next() {
		var c chaptered
		if err := rows.Scan(&c.id, &c.source); err != nil {
			return errors.Join(err, rows.Close())
		}
		found = append(found, c)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var changed []string
	for _, c := range found {
		source := &fractalv1.MediaSource{}
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(c.source), source); err != nil {
			return err
		}
		var w written
		err := s.db.Write(ctx, func(tx *sql.Tx) (err error) {
			w, err = s.sync(ctx, tx, c.id, source)
			return err
		})
		if store.IsForeignKeyViolation(err) {
			continue // deleted meanwhile
		}
		if err != nil {
			return err
		}
		if w.changed {
			changed = append(changed, c.id)
		}
	}
	if len(changed) > 0 {
		s.o.Changed(ctx, changed)
	}
	return nil
}

// print is the fingerprint of an episode's start.
type print struct {
	id     string
	number int
	head   []uint32
}

// season returns the fingerprints of the other episodes of an episode's season
// that were read from their files as they are, nearest first, and the number of
// the episode itself.
func season(ctx context.Context, q store.Querier, itemID string) (number int, others []print, err error) {
	var show string
	var seasonNumber int
	err = q.QueryRowContext(ctx, "SELECT tv_show_id, season_number, episode_number FROM episodes WHERE id = ?", itemID).
		Scan(&show, &seasonNumber, &number)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, nil
	}
	if err != nil {
		return 0, nil, err
	}
	rows, err := q.QueryContext(ctx, `SELECT e.id, e.episode_number, a.head FROM episodes e
		JOIN items i ON i.id = e.id JOIN marker_analyses a ON a.item_id = e.id
		WHERE e.tv_show_id = ? AND e.season_number = ? AND e.id != ? AND i.missing_since IS NULL AND length(a.head) > 0
			AND a.source_size = i.file_size AND a.source_mtime = i.file_mtime
		ORDER BY abs(e.episode_number - ?), e.episode_number, e.id`, show, seasonNumber, itemID, number)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var p print
		var head []byte
		if err := rows.Scan(&p.id, &p.number, &head); err != nil {
			return 0, nil, err
		}
		p.head = items(head)
		others = append(others, p)
	}
	return number, others, rows.Err()
}

// correlate finds the intro and the recap of an episode in what its start
// shares with those of others.
func correlate(head []uint32, others []print, settings *fractalv1.MarkerDetectionSpec) (intro, recap []candidate) {
	shortest, longest := settings.GetMinIntroDuration().AsDuration(), settings.GetMaxIntroDuration().AsDuration()
	// What each other episode shares with this one.
	var (
		found  [][]stretch
		intros []stretch
	)
	for _, o := range others[:min(partners, len(others))] {
		common := shared(head, o.head)
		found = append(found, common)
		// The longest that could be an intro.
		if i := slices.IndexFunc(common, func(c stretch) bool {
			return c.end-c.start >= shortest && c.end-c.start <= longest
		}); i >= 0 {
			intros = append(intros, common[i])
		}
	}
	if len(intros) == 0 {
		return nil, nil
	}
	// The one that most of the others agree with.
	agreeing := func(a stretch) (n int) {
		for _, b := range intros {
			if same(candidate{start: a.start, end: a.end}, candidate{start: b.start, end: b.end}) {
				n++
			}
		}
		return n
	}
	best := slices.MaxFunc(intros, func(a, b stretch) int {
		return cmp.Or(cmp.Compare(agreeing(a), agreeing(b)), cmp.Compare(a.end-a.start, b.end-b.start))
	})
	round := func(v float64) float64 { return math.Round(v*100) / 100 }
	chosen := candidate{start: best.start, end: best.end, confidence: round(best.confidence)}
	if chosen.start < 2*time.Second {
		chosen.start = 0
	}
	intro = []candidate{chosen}
	// A recap opens with something the episodes share, "previously on", and
	// runs, each with its own pictures, up to the intro.
	for _, common := range found {
		for _, c := range common {
			if c.start < 10*time.Second && c.end <= chosen.start-5*time.Second {
				start := c.start
				if start < 2*time.Second {
					start = 0
				}
				return intro, []candidate{{start: start, end: chosen.start, confidence: round(c.confidence * 0.9)}}
			}
		}
	}
	return intro, nil
}

// detection is what a task found, checked, and the season's answer to it.
type detection struct {
	itemID, taskID string
	size, mtime    int64
	source         *fractalv1.MediaSource
	found          map[fractalv1.Marker_Type][]candidate
	types          []fractalv1.Marker_Type
	spec           *fractalv1.MarkerDetectionSpec
	head, tail     []byte
	tailStart      time.Duration
	pending        bool
	others         map[string]map[fractalv1.Marker_Type][]candidate // by episode
}

// Detected works out what a marker detection task's completion is to write,
// outside the transaction that completes it. apply writes it there, and returns
// what the task's output says and the items that changed. done must be called
// once that transaction has ended.
func (s *Service) Detected(ctx context.Context, itemID, taskID string, spec *fractalv1.MarkerDetectionSpec,
	req *fractalv1.CompleteLeaseRequest,
) (
	apply func(context.Context, *sql.Tx) (*fractalv1.MarkerDetectionSummary, []string, error), done func(), err error,
) {
	s.detecting.Lock()
	d, err := s.prepare(ctx, itemID, taskID, spec, req)
	if err != nil {
		s.detecting.Unlock()
		return nil, nil, err
	}
	return func(ctx context.Context, tx *sql.Tx) (*fractalv1.MarkerDetectionSummary, []string, error) {
		return s.store(ctx, tx, d)
	}, s.detecting.Unlock, nil
}

func (s *Service) prepare(ctx context.Context, itemID, taskID string, spec *fractalv1.MarkerDetectionSpec,
	req *fractalv1.CompleteLeaseRequest,
) (*detection, error) {
	item, err := catalog.LoadItem(ctx, s.db.Reader(), catalog.Everything, itemID)
	if err != nil {
		return nil, err
	}
	d := &detection{
		itemID: itemID, taskID: taskID, source: item.Source, spec: spec,
		found: map[fractalv1.Marker_Type][]candidate{}, others: map[string]map[fractalv1.Marker_Type][]candidate{},
	}
	err = s.db.Reader().QueryRowContext(ctx, "SELECT file_size, file_mtime FROM items WHERE id = ?", itemID).Scan(&d.size, &d.mtime)
	if err != nil {
		return nil, err
	}
	duration := item.Source.GetDuration().AsDuration()
	if len(req.Markers) > maxFound {
		return nil, apierr.InvalidField("markers", "holds more than %d", maxFound)
	}
	for _, m := range req.Markers {
		if err := valid(m, duration, "markers."); err != nil {
			return nil, err
		}
		if !(m.Confidence >= 0 && m.Confidence <= 1) {
			return nil, apierr.InvalidField("markers.confidence", "must be between 0 and 1")
		}
		if slices.Contains(spec.GetDetectTypes(), m.Type) && m.Confidence >= spec.GetMinConfidence() {
			end := m.EndTime.AsDuration()
			if duration > 0 {
				end = min(end, duration)
			}
			d.found[m.Type] = append(d.found[m.Type], candidate{m.StartTime.AsDuration(), end, m.Confidence})
		}
	}
	// What the task looks for itself: what it does not report is not there.
	for _, t := range []fractalv1.Marker_Type{fractalv1.Marker_CREDITS, fractalv1.Marker_PREVIEW} {
		if slices.Contains(spec.GetDetectTypes(), t) {
			d.types = append(d.types, t)
		}
	}
	if len(req.Fingerprints) > 2 {
		return nil, apierr.InvalidField("fingerprints", "holds more than 2")
	}
	for _, p := range req.Fingerprints {
		if len(p.Items)%4 != 0 || len(p.Items) > maxPrint {
			return nil, apierr.InvalidField("fingerprints.items", "must be 32-bit integers, at most 1 MiB of them")
		}
		if p.StartTime.AsDuration() == 0 && d.head == nil {
			d.head = p.Items
		} else {
			d.tail, d.tailStart = p.Items, p.StartTime.AsDuration()
		}
	}
	if len(d.head) == 0 || item.Movie {
		return d, nil
	}

	number, others, err := season(ctx, s.db.Reader(), itemID)
	if err != nil {
		return nil, err
	}
	if len(others) == 0 {
		d.pending = true
		return d, nil
	}
	mine := print{id: itemID, number: number, head: items(d.head)}
	wantIntro, wantRecap := slices.Contains(spec.GetDetectTypes(), fractalv1.Marker_INTRO),
		slices.Contains(spec.GetDetectTypes(), fractalv1.Marker_RECAP)
	found := func(intro, recap []candidate) map[fractalv1.Marker_Type][]candidate {
		sure := func(c []candidate) []candidate {
			return slices.DeleteFunc(c, func(c candidate) bool { return c.confidence < spec.GetMinConfidence() })
		}
		out := map[fractalv1.Marker_Type][]candidate{}
		if wantIntro {
			out[fractalv1.Marker_INTRO] = sure(intro)
		}
		if wantRecap {
			out[fractalv1.Marker_RECAP] = sure(recap)
		}
		return out
	}
	for kind, c := range found(correlate(mine.head, others, spec)) {
		d.found[kind] = c
		d.types = append(d.types, kind)
	}
	// The episodes that had nothing to be compared with, or shared nothing, may
	// now: this one is put first among those they are compared with.
	for _, other := range others {
		var has bool
		err := s.db.Reader().QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM markers WHERE item_id = ? AND type = ?)",
			other.id, int32(fractalv1.Marker_INTRO)).Scan(&has)
		if err != nil {
			return nil, err
		}
		if has {
			continue
		}
		_, theirs, err := season(ctx, s.db.Reader(), other.id)
		if err != nil {
			return nil, err
		}
		theirs = slices.DeleteFunc(theirs, func(p print) bool { return p.id == itemID })
		intro, recap := correlate(other.head, append([]print{mine}, theirs...), spec)
		if len(intro) > 0 {
			d.others[other.id] = found(intro, recap)
		}
	}
	return d, nil
}

func (s *Service) store(ctx context.Context, tx *sql.Tx, d *detection) (*fractalv1.MarkerDetectionSummary, []string, error) {
	_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO marker_analyses
			(item_id, source_size, source_mtime, task_id, head, tail, tail_start_us, create_time) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		d.itemID, d.size, d.mtime, d.taskID, d.head, d.tail, d.tailStart.Microseconds(), s.o.Now().UnixMicro())
	if err != nil {
		return nil, nil, err
	}
	total, err := s.sync(ctx, tx, d.itemID, d.source)
	if err != nil {
		return nil, nil, err
	}
	total.skippedManual = 0 // counted once, against what was detected
	for _, kind := range d.types {
		w, err := s.write(ctx, tx, d.itemID, kind, fractalv1.Marker_DETECTED, d.taskID, d.found[kind])
		if err != nil {
			return nil, nil, err
		}
		total.add(w)
	}
	var changed []string
	if total.changed {
		changed = append(changed, d.itemID)
	}
	summary := &fractalv1.MarkerDetectionSummary{
		MarkersCreated: int32(total.created), MarkersSkippedManual: int32(total.skippedManual),
		FingerprintEmitted: len(d.head) > 0, IntroDetectionPending: d.pending,
	}
	for id, found := range d.others {
		var theirs written
		for kind, c := range found {
			w, err := s.write(ctx, tx, id, kind, fractalv1.Marker_DETECTED, d.taskID, c)
			if store.IsForeignKeyViolation(err) {
				break // deleted meanwhile
			}
			if err != nil {
				return nil, nil, err
			}
			theirs.add(w)
		}
		if theirs.changed {
			changed = append(changed, id)
		}
	}
	return summary, changed, nil
}
