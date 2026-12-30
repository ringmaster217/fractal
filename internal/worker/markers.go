package worker

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/media"
)

// Marker detection (spec section 6.7.1). The end of a file is searched for
// credits by its black frames and silences; for an episode, the sound of its
// start and end is fingerprinted, for the server to compare across the season.

const (
	// creditsTail is how much of the end of a file is searched: this share of
	// it, and no more than maxTail.
	creditsShare = 0.3
	maxTail      = 15 * time.Minute
	// fingerprintShare and maxFingerprint bound each part fingerprinted.
	fingerprintShare = 0.5
	maxFingerprint   = 10 * time.Minute

	shortestCredits = 15 * time.Second
)

// interval is a stretch of a file.
type interval struct{ start, end time.Duration }

var (
	blackLine   = regexp.MustCompile(`black_start:\s*(-?[\d.]+)\s+black_end:\s*(-?[\d.]+)`)
	silentStart = regexp.MustCompile(`silence_start:\s*(-?[\d.]+)`)
	silentEnd   = regexp.MustCompile(`silence_end:\s*(-?[\d.]+)`)
)

// parseDetections reads what ffmpeg's blackdetect and silencedetect logged of a
// part of a file that began at from and ran to end.
func parseDetections(log []byte, from, end time.Duration) (black, silent []interval) {
	at := func(s []byte) time.Duration {
		v, _ := strconv.ParseFloat(string(s), 64)
		return max(from, min(end, from+time.Duration(v*float64(time.Second))))
	}
	for _, m := range blackLine.FindAllSubmatch(log, -1) {
		black = append(black, interval{at(m[1]), at(m[2])})
	}
	starts, ends := silentStart.FindAllSubmatch(log, -1), silentEnd.FindAllSubmatch(log, -1)
	for i, m := range starts {
		s := interval{at(m[1]), end}
		if i < len(ends) {
			s.end = at(ends[i][1])
		}
		silent = append(silent, s)
	}
	return black, silent
}

// detectCredits finds the credits, and what follows them in an episode, in the
// black and silent stretches of the end of a file that is duration long.
func detectCredits(black, silent []interval, duration time.Duration, episode bool) []*fractalv1.Marker {
	// A logo or a card does not break a run of credits.
	var runs []interval
	for _, b := range black {
		if n := len(runs); n > 0 && b.start-runs[n-1].end < 5*time.Second {
			runs[n-1].end = max(runs[n-1].end, b.end)
			continue
		}
		runs = append(runs, b)
	}
	var credits interval
	for _, r := range runs {
		if r.end-r.start >= shortestCredits && r.end-r.start >= credits.end-credits.start {
			credits = r
		}
	}

	quietAt := func(t time.Duration) bool {
		return slices.ContainsFunc(silent, func(s interval) bool { return s.start-2*time.Second <= t && t <= s.end+2*time.Second })
	}
	marker := func(typ fractalv1.Marker_Type, start, end time.Duration, confidence float64) *fractalv1.Marker {
		return &fractalv1.Marker{
			Type: typ, StartTime: durationpb.New(start), EndTime: durationpb.New(end),
			Confidence: math.Round(min(1, confidence)*100) / 100,
		}
	}
	if credits.end == 0 {
		// No long black stretch: the last fade to black and quiet may be where
		// they start over the picture. It is a guess.
		for i := len(black) - 1; i >= 0; i-- {
			if b := black[i]; duration-b.end >= shortestCredits && quietAt(b.start) {
				return []*fractalv1.Marker{marker(fractalv1.Marker_CREDITS, b.end, duration, 0.5)}
			}
		}
		return nil
	}

	confidence := 0.6
	toTheEnd := duration-credits.end < 10*time.Second
	if toTheEnd {
		confidence, credits.end = 0.85, duration
	}
	confidence += 0.1 * min(1, (credits.end-credits.start).Seconds()/60)
	if quietAt(credits.start) {
		confidence += 0.05
	}
	out := []*fractalv1.Marker{marker(fractalv1.Marker_CREDITS, credits.start, credits.end, confidence)}
	// A short piece after an episode's credits shows what is to come.
	if rest := duration - credits.end; episode && rest >= 10*time.Second && rest <= 2*time.Minute {
		out = append(out, marker(fractalv1.Marker_PREVIEW, credits.end, duration, confidence))
	}
	return out
}

func markers(ctx context.Context, job *Job) (*fractalv1.CompleteLeaseRequest, error) {
	spec := job.Lease.GetTask().GetMarkerDetectionSpec()
	file, src, err := source(ctx, job)
	if err != nil {
		return nil, err
	}
	duration := src.GetDuration().AsDuration()
	if duration <= 0 {
		return nil, Permanent(errors.New("the length of the file is not known"))
	}
	summary := &fractalv1.MarkerDetectionSummary{}
	out := &fractalv1.CompleteLeaseRequest{Output: &fractalv1.CompleteLeaseRequest_MarkerOutput{MarkerOutput: summary}}
	audio := speechStream(src.GetAudio(), "")
	wanted := func(t fractalv1.Marker_Type) bool { return slices.Contains(spec.GetDetectTypes(), t) }

	if wanted(fractalv1.Marker_CREDITS) || wanted(fractalv1.Marker_PREVIEW) {
		from := duration - min(maxTail, time.Duration(float64(duration)*creditsShare))
		var black, silent []interval
		if black, silent, err = job.detect(ctx, file, src, audio, from, duration); err != nil {
			return nil, err
		}
		episode := job.Lease.GetTask().GetMarkerDetectionSpec().GetEmitFingerprint()
		for _, m := range detectCredits(black, silent, duration, episode) {
			if wanted(m.Type) && m.Confidence >= spec.GetMinConfidence() {
				job.Logf("%s from %v to %v (confidence %.2f)", m.Type, m.StartTime.AsDuration(), m.EndTime.AsDuration(), m.Confidence)
				out.Markers = append(out.Markers, m)
			}
		}
	}

	if spec.GetEmitFingerprint() && audio != nil {
		length := min(maxFingerprint, time.Duration(float64(duration)*fingerprintShare))
		for _, from := range []time.Duration{0, duration - length} {
			print, err := job.fingerprint(ctx, file, audio.StreamIndex, from, length)
			if err != nil {
				return nil, err
			}
			out.Fingerprints = append(out.Fingerprints, print)
		}
		summary.FingerprintEmitted = true
	}
	return out, nil
}

// detect runs ffmpeg's black and silence detectors over a file from a point to
// its end.
func (j *Job) detect(ctx context.Context, file string, src *fractalv1.MediaSource, audio *fractalv1.AudioStream,
	from, end time.Duration,
) (black, silent []interval, err error) {
	args := []string{"-hide_banner", "-nostdin", "-nostats", "-loglevel", "info", "-ss", seconds(from), "-i", media.FileArg(file)}
	if v := src.GetVideo(); v != nil {
		args = append(args, "-map", "0:v:0", "-vf", "fps=4,scale=320:-2,blackdetect=d=0.5:pic_th=0.88:pix_th=0.10")
	}
	if audio != nil {
		args = append(args, "-map", "0:"+strconv.Itoa(int(audio.StreamIndex)), "-af", "silencedetect=n=-50dB:d=0.3")
	}
	if src.GetVideo() == nil && audio == nil {
		return nil, nil, nil
	}
	log := &logBuffer{}
	cmd := j.Command(ctx, j.Tools.FFmpeg, append(args, "-f", "null", "-")...)
	cmd.Stderr = log
	j.Logf("$ ffmpeg (black and silence detection from %v)", from)
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		text, _ := log.snapshot()
		return nil, nil, fmt.Errorf("ffmpeg failed (%w): %s", err, lastLine(string(text)))
	}
	text, _ := log.snapshot()
	black, silent = parseDetections(text, from, end)
	return black, silent, nil
}

func seconds(d time.Duration) string { return strconv.FormatFloat(d.Seconds(), 'f', 3, 64) }

// fingerprint computes the chromaprint of a part of a file's audio.
func (j *Job) fingerprint(ctx context.Context, file string, stream int32, from, length time.Duration) (
	*fractalv1.AudioFingerprint, error,
) {
	dir, err := os.MkdirTemp("", "fractal-fingerprint-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	wav := filepath.Join(dir, "audio.wav")
	err = j.RunFFmpeg(ctx, dir, 0, "-y", "-ss", seconds(from), "-t", seconds(length), "-i", media.FileArg(file),
		"-map", "0:"+strconv.Itoa(int(stream)), "-ac", "1", "-ar", "11025", "-c:a", "pcm_s16le", wav)
	if err != nil {
		return nil, err
	}
	cmd := j.Command(ctx, j.Tools.Fpcalc, "-raw", "-json", "-length", strconv.Itoa(int(length.Seconds())+1), wav)
	cmd.Stderr = j.Log()
	data, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	// fpcalc fails on audio too short to have a fingerprint: it has none.
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return nil, fmt.Errorf("running fpcalc: %w", err)
	}
	var found struct{ Fingerprint []uint32 }
	if err == nil {
		if err := json.Unmarshal(data, &found); err != nil {
			return nil, fmt.Errorf("reading what fpcalc wrote: %w", err)
		}
	}
	items := make([]byte, 4*len(found.Fingerprint))
	for i, v := range found.Fingerprint {
		binary.LittleEndian.PutUint32(items[4*i:], v)
	}
	return &fractalv1.AudioFingerprint{StartTime: durationpb.New(from), Duration: durationpb.New(length), Items: items}, nil
}
