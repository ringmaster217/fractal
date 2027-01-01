package worker

// The TRANSCRIPTION task (spec sections 6.3 and 7.3): the speech of one audio
// stream, written down by whisper.cpp's whisper-cli.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/language"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/durationpb"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/media"
	"github.com/ringmaster217/fractal/internal/transcode"
)

const (
	transcriptName = "transcript.json"
	// audioName and outputName are what the program reads and writes, beside
	// the transcript and removed before it is delivered.
	audioName  = "audio.wav"
	outputName = "whisper"
)

var (
	// What whisper-cli says on standard error.
	whisperProgress = regexp.MustCompile(`progress =\s*(\d+)%`)
	whisperDetected = regexp.MustCompile(`auto-detected language: (\S+) \(p = ([0-9.]+)\)`)
	whisperSpeech   = regexp.MustCompile(`vad_segment_info: orig_start: ([0-9.]+), orig_end: ([0-9.]+), vad_start: ([0-9.]+), vad_end: ([0-9.]+)`)
	specialToken    = regexp.MustCompile(`^\[_.*\]$`)
	quantized       = regexp.MustCompile(`-q[0-9]+(_[0-9]+)?$`)
)

// modelFile picks the whisper.cpp model file that stands for a model and a
// compute type, and says how it differs from what was asked, if it does.
// whisper.cpp has no compute types: its files are 16 bit floating point, or
// quantized to integers (ggml-{name}-q8_0.bin and the like).
func modelFile(dir, name string, compute fractalv1.TranscriptionSettings_ComputeType) (file, note string, err error) {
	exact := filepath.Join(dir, "ggml-"+name+".bin")
	_, statErr := os.Stat(exact)
	have := statErr == nil
	var small []string
	if !quantized.MatchString(name) {
		found, _ := filepath.Glob(filepath.Join(dir, "ggml-"+name+"-q*.bin"))
		for _, f := range found {
			if quantized.MatchString(strings.TrimSuffix(f, ".bin")) {
				small = append(small, f)
			}
		}
		// The most bits first.
		slices.Sort(small)
		slices.Reverse(small)
	}
	integers := wantsIntegers(compute)
	switch {
	case integers && len(small) > 0:
		file, note = small[0], "compute type "+compute.String()+" is approximated by the quantized model "+filepath.Base(small[0])
	case have && integers && !quantized.MatchString(name):
		file, note = exact, "there is no quantized "+name+" model: compute type "+compute.String()+" is not applied"
	case have:
		file = exact
		if compute == fractalv1.TranscriptionSettings_FLOAT32 {
			note = "whisper.cpp models are 16 bit floating point: FLOAT32 is approximated by " + filepath.Base(exact)
		}
	case len(small) > 0:
		file, note = small[0], "there is only a quantized "+name+" model: using "+filepath.Base(small[0])
	default:
		return "", "", fmt.Errorf("there is no model %q in %s", name, dir)
	}
	return file, note, nil
}

// resolveModel is modelFile, after fetching the file that suits the model and
// the compute type if it is not there and can be fetched. A file of the right
// kind that is there is used as it is, and one of the other kind stands in if
// fetching fails.
func resolveModel(ctx context.Context, job *Job, name string, compute fractalv1.TranscriptionSettings_ComputeType,
) (file, note string, err error) {
	dir, downloads := job.Tools.ModelsDir, job.Tools.Downloads
	file, note, err = modelFile(dir, name, compute)
	integers := wantsIntegers(compute)
	// A name such as base-q5_1 says which file is meant.
	exactly := quantized.MatchString(name)
	if err == nil && (exactly || quantized.MatchString(strings.TrimSuffix(file, ".bin")) == integers) {
		return file, note, nil
	}
	want := name
	if integers && !exactly {
		// The most bits first.
		for _, suffix := range []string{"-q8_0", "-q5_1", "-q5_0"} {
			if downloads.has(name + suffix) {
				want = name + suffix
				break
			}
		}
	}
	if _, statErr := os.Stat(modelPath(dir, want)); statErr == nil || !downloads.has(want) {
		return file, note, err
	}
	if _, failed := downloads.fetch(ctx, dir, want, job.Logf); failed != nil {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		if err == nil {
			job.Logf("downloading the model %q: %v", want, failed)
			return file, note, nil
		}
		return "", "", fmt.Errorf("downloading the model %q: %w", want, failed)
	}
	return modelFile(dir, name, compute)
}

func wantsIntegers(compute fractalv1.TranscriptionSettings_ComputeType) bool {
	return compute == fractalv1.TranscriptionSettings_INT8 || compute == fractalv1.TranscriptionSettings_INT8_FLOAT16
}

// voiceModel is the voice activity model to use, fetched if there is none, or
// "" to do without.
func voiceModel(ctx context.Context, job *Job) (string, error) {
	dir, downloads := job.Tools.ModelsDir, job.Tools.Downloads
	if found := vadModel(dir); found != "" || !downloads.has(vadName) {
		return found, nil
	}
	path, err := downloads.fetch(ctx, dir, vadName, job.Logf)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		job.Logf("downloading the voice activity model: %v", err)
		return "", nil
	}
	return path, nil
}

// vadModel is the newest voice activity model in dir, or "".
func vadModel(dir string) string {
	found, _ := filepath.Glob(filepath.Join(dir, "ggml-silero-*.bin"))
	if len(found) == 0 {
		return ""
	}
	return slices.Max(found)
}

// speechStream picks the audio stream to transcribe: one in the language asked
// for, else the default one, and no commentary if there is anything else.
func speechStream(streams []*fractalv1.AudioStream, code string) *fractalv1.AudioStream {
	rank := func(s *fractalv1.AudioStream) int {
		n := 0
		title := strings.ToLower(s.Title)
		if !strings.Contains(title, "commentary") && !strings.Contains(title, "descripti") {
			n += 4
		}
		if code != "" && baseLanguage(s.LanguageCode) == code {
			n += 2
		}
		if s.IsDefault {
			n++
		}
		return n
	}
	var best *fractalv1.AudioStream
	for _, s := range streams {
		if best == nil || rank(s) > rank(best) {
			best = s
		}
	}
	return best
}

// baseLanguage is the language of a BCP-47 tag, or "".
func baseLanguage(code string) string {
	tag, err := language.Parse(code)
	if err != nil || code == "" {
		return ""
	}
	base, _ := tag.Base()
	return base.String()
}

// span is a stretch of speech that whisper.cpp kept, where it is in the film
// and where in the audio it was given once the silences were taken out.
type span struct{ start, end, keptStart, keptEnd time.Duration }

// inFilm is where a time of the kept audio is in the film. A time between two
// stretches belongs to the earlier if it ends something.
func inFilm(spans []span, t time.Duration, ending bool) time.Duration {
	i := -1
	for i+1 < len(spans) && (spans[i+1].keptStart < t || !ending && spans[i+1].keptStart == t) {
		i++
	}
	switch {
	case len(spans) == 0:
		return t
	case i < 0:
		return spans[0].start
	case t <= spans[i].keptEnd || ending || i+1 == len(spans):
		return min(spans[i].start+t-spans[i].keptStart, spans[i].end)
	}
	return spans[i+1].start
}

// whisperOutput is what "whisper-cli -ojf" writes, as far as it is read.
type whisperOutput struct {
	Result struct {
		Language string `json:"language"`
	} `json:"result"`
	Transcription []struct {
		Offsets whisperOffsets `json:"offsets"`
		Text    string         `json:"text"`
		Tokens  []struct {
			Text    string          `json:"text"`
			Offsets *whisperOffsets `json:"offsets"`
			P       float64         `json:"p"`
		} `json:"tokens"`
	} `json:"transcription"`
}

type whisperOffsets struct{ From, To int64 } // milliseconds

// escapeControls escapes the control characters inside the strings of a JSON
// document, which whisper-cli writes as they are.
func escapeControls(data []byte) []byte {
	out := make([]byte, 0, len(data))
	inString, escaped := false, false
	for _, b := range data {
		switch {
		case escaped:
			escaped = false
		case inString && b == '\\':
			escaped = true
		case b == '"':
			inString = !inString
		case inString && b < 0x20:
			out = fmt.Appendf(out, `\u%04x`, b)
			continue
		}
		out = append(out, b)
	}
	return out
}

// Languages written without spaces between words: every token is a word.
var unspaced = map[string]bool{"zh": true, "ja": true, "th": true, "lo": true, "my": true, "km": true, "yue": true}

func punctuation(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) })
}

type word struct {
	start, end time.Duration
	text       string
	p          float64
	tokens     int
}

// transcriptOf turns what whisper-cli wrote into the transcript. spans are the
// stretches of speech it kept, none without voice activity detection; filtered
// says there was such detection, whose times of words are in the kept audio.
func transcriptOf(raw []byte, spans []span, filtered, words bool) (*fractalv1.TranscriptContent, error) {
	var in whisperOutput
	if err := json.Unmarshal(escapeControls(raw), &in); err != nil {
		return nil, fmt.Errorf("reading what whisper-cli wrote: %w", err)
	}
	out := &fractalv1.TranscriptContent{LanguageCode: in.Result.Language}
	ms := func(n int64) time.Duration { return time.Duration(n) * time.Millisecond }
	var last time.Duration
	for _, s := range in.Transcription {
		text := strings.TrimSpace(s.Text)
		if text == "" || text == "[BLANK_AUDIO]" {
			continue
		}
		start, end := ms(s.Offsets.From), ms(s.Offsets.To)
		var (
			found []*word
			// shift stands in for the stretches, should the program not have
			// said what they are.
			shift   time.Duration
			shifted bool
		)
		for _, t := range s.Tokens {
			if t.Offsets == nil || specialToken.MatchString(t.Text) {
				continue
			}
			from, to := ms(t.Offsets.From), ms(t.Offsets.To)
			switch {
			case len(spans) > 0:
				from, to = inFilm(spans, from, false), inFilm(spans, to, true)
			case filtered:
				if !shifted {
					shift, shifted = start-from, true
				}
				from, to = min(max(from+shift, start), end), min(max(to+shift, start), end)
			}
			punct := punctuation(t.Text)
			begins := len(found) == 0 || strings.HasPrefix(t.Text, " ") && !punct || unspaced[in.Result.Language] && !punct
			if begins {
				found = append(found, &word{start: from, end: to})
			}
			w := found[len(found)-1]
			w.text += t.Text
			w.p, w.tokens = w.p+t.P, w.tokens+1
			// The time of a mark says little: it may lie in the next silence.
			if !punct {
				w.end = max(w.end, to)
			}
		}
		segment := &fractalv1.TranscriptContent_Segment{Text: text}
		if len(found) > 0 {
			start, end = found[0].start, found[len(found)-1].end
		}
		start = max(start, last)
		end = max(end, start)
		last = start
		segment.StartTime, segment.EndTime = durationpb.New(start), durationpb.New(end)
		if words {
			at := start
			for _, w := range found {
				if strings.TrimSpace(w.text) == "" {
					continue
				}
				from := min(max(w.start, at), end)
				to := min(max(w.end, from), end)
				at = from
				segment.Words = append(segment.Words, &fractalv1.TranscriptContent_Word{
					StartTime: durationpb.New(from), EndTime: durationpb.New(to), Text: strings.TrimSpace(w.text),
					Confidence: math.Round(min(max(w.p/float64(w.tokens), 0), 1)*1000) / 1000,
				})
			}
		}
		out.Segments = append(out.Segments, segment)
	}
	return out, nil
}

// whisperRun is what a run of whisper-cli said besides its output.
type whisperRun struct {
	spans      []span
	confidence float64
	lastLine   string
}

// readWhisper follows the program's standard error, logging it.
func readWhisper(r io.Reader, log io.Writer, total time.Duration, report func(*fractalv1.Progress)) whisperRun {
	var out whisperRun
	started := time.Now()
	seconds := func(s string) time.Duration {
		v, _ := strconv.ParseFloat(s, 64)
		return time.Duration(math.Round(v*100)) * 10 * time.Millisecond
	}
	lines := bufio.NewScanner(r)
	for lines.Scan() {
		line := lines.Text()
		_, _ = fmt.Fprintln(log, line)
		if strings.TrimSpace(line) != "" {
			out.lastLine = line
		}
		if m := whisperProgress.FindStringSubmatch(line); m != nil {
			percent, _ := strconv.Atoi(m[1])
			percent = min(percent, 100)
			done := total * time.Duration(percent) / 100
			p := &fractalv1.Progress{
				Percent: int32(percent), ProcessedDuration: durationpb.New(done), TotalDuration: durationpb.New(total),
			}
			if elapsed := time.Since(started); elapsed > 0 {
				p.SpeedFactor = float64(done) / float64(elapsed)
			}
			report(p)
		}
		if m := whisperSpeech.FindStringSubmatch(line); m != nil {
			out.spans = append(out.spans, span{seconds(m[1]), seconds(m[2]), seconds(m[3]), seconds(m[4])})
		}
		if m := whisperDetected.FindStringSubmatch(line); m != nil {
			out.confidence, _ = strconv.ParseFloat(m[2], 64)
		}
	}
	_, _ = io.Copy(io.Discard, r) // a line too long to scan
	return out
}

// whisperVersion is what the program calls itself, or "".
func whisperVersion(ctx context.Context, program string) string {
	out, err := output(ctx, program, "--version")
	if err != nil {
		return ""
	}
	_, version, ok := strings.Cut(strings.TrimSpace(out), "version:")
	if !ok {
		return ""
	}
	return "whisper.cpp " + strings.TrimSpace(version)
}

func transcribe(ctx context.Context, job *Job) (*fractalv1.CompleteLeaseRequest, error) {
	spec := job.Lease.GetTask().GetTranscriptionSpec()
	name := transcode.ModelName(spec)
	if name == "" || name != filepath.Base(name) {
		return nil, Permanent(fmt.Errorf("the task names no model this worker could have: %q", name))
	}
	code := ""
	if wanted := spec.GetLanguageCode(); wanted != "" {
		if code = baseLanguage(wanted); code == "" {
			return nil, Permanent(fmt.Errorf("%q is not a language", wanted))
		}
	}
	file, src, err := source(ctx, job)
	if err != nil {
		return nil, err
	}
	stream := speechStream(src.GetAudio(), code)
	if stream == nil {
		return nil, Permanent(errors.New("the source has no audio"))
	}
	// After the source is known to be worth it, as a model may be large.
	model, note, err := resolveModel(ctx, job, name, spec.GetComputeType())
	if err != nil {
		return nil, err
	}
	if note != "" {
		job.Logf("%s", note)
	}
	dir, err := job.OutputDir(ctx)
	if err != nil {
		return nil, err
	}
	audio := filepath.Join(dir, audioName)
	// Silence stands for any time before the stream starts, so that the times
	// of the transcript are the film's.
	args := []string{
		"-hide_banner", "-nostdin", "-loglevel", "warning", "-y", "-i", media.FileArg(file),
		"-map", "0:" + strconv.Itoa(int(stream.StreamIndex)), "-ac", "1", "-ar", "16000",
		"-af", "aresample=async=1:first_pts=0", "-c:a", "pcm_s16le", audio,
	}
	job.Logf("$ ffmpeg %s", strings.Join(args, " "))
	if err := job.Command(ctx, job.Tools.FFmpeg, args...).Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("extracting the audio: %w", err)
	}

	args = []string{
		"-m", model, "-f", audio, "-l", "auto", "-ojf", "-of", filepath.Join(dir, outputName), "-pp",
		"-t", strconv.Itoa(min(runtime.NumCPU(), 8)),
	}
	if code != "" {
		args[5] = code
	}
	if n := spec.GetBeamSize(); n > 0 {
		args = append(args, "-bs", strconv.Itoa(int(n)))
	}
	if spec.GetDevice() == fractalv1.TranscriptionSettings_CPU {
		args = append(args, "-ng")
	}
	filtered := false
	if spec.GetVadFilter() {
		vad, err := voiceModel(ctx, job)
		if err != nil {
			return nil, err
		}
		if vad != "" {
			args, filtered = append(args, "--vad", "-vm", vad), true
		} else {
			job.Logf("there is no voice activity model (ggml-silero-*.bin) in %s: transcribing without the filter", job.Tools.ModelsDir)
		}
	}
	run, err := runWhisper(ctx, job, dir, src.GetDuration().AsDuration(), args)
	if err != nil {
		return nil, err
	}

	raw, err := os.ReadFile(filepath.Join(dir, outputName+".json")) //nolint:gosec // The task's own directory.
	if err != nil {
		return nil, fmt.Errorf("whisper-cli wrote no transcript: %s", run.lastLine)
	}
	out, err := transcriptOf(raw, run.spans, filtered, spec.GetWordTimestamps())
	if err != nil {
		return nil, err
	}
	encoded, err := protojson.Marshal(out)
	if err != nil {
		return nil, err
	}
	if err := errors.Join(os.Remove(audio), os.Remove(filepath.Join(dir, outputName+".json")),
		os.WriteFile(filepath.Join(dir, transcriptName), encoded, 0o644)); err != nil { //nolint:gosec // As the other output.
		return nil, err
	}
	confidence := run.confidence
	if code != "" {
		confidence = 1
	}
	return &fractalv1.CompleteLeaseRequest{Output: &fractalv1.CompleteLeaseRequest_TranscriptOutput{
		TranscriptOutput: &fractalv1.TranscriptSummary{
			LanguageCode: out.LanguageCode, LanguageConfidence: confidence, Model: name,
			EngineVersion: whisperVersion(ctx, job.Tools.WhisperCLI),
		},
	}}, nil
}

func runWhisper(ctx context.Context, job *Job, dir string, total time.Duration, args []string) (whisperRun, error) {
	cmd := job.Command(ctx, job.Tools.WhisperCLI, args...)
	cmd.Dir = dir
	cmd.Stderr, cmd.Stdout = nil, nil // standard output is the words themselves
	job.Logf("$ whisper-cli %s", strings.Join(args, " "))
	said, err := cmd.StderrPipe()
	if err != nil {
		return whisperRun{}, err
	}
	if err := cmd.Start(); err != nil {
		return whisperRun{}, fmt.Errorf("starting whisper-cli: %w", err)
	}
	run := readWhisper(said, job.Log(), total, job.SetProgress)
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return run, ctx.Err()
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return run, fmt.Errorf("whisper-cli failed (%w): %s", err, run.lastLine)
		}
		return run, fmt.Errorf("running whisper-cli: %w", err)
	}
	return run, nil
}
