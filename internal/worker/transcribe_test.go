package worker

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

func modelsDir(t *testing.T, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, "ggml-"+name+".bin"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestModels(t *testing.T) {
	dir := modelsDir(t, "base", "base-q8_0", "base-q5_1", "small-q5_1", "large-v3-turbo", "silero-v5.1.2", "silero-v6.2.0")
	want := "base base-q5_1 base-q8_0 large-v3-turbo small small-q5_1"
	if got := strings.Join(models(dir), " "); got != want {
		t.Errorf("models: %s", got)
	}
	if got := filepath.Base(vadModel(dir)); got != "ggml-silero-v6.2.0.bin" {
		t.Errorf("vad: %s", got)
	}

	for _, c := range []struct {
		name    string
		compute fractalv1.TranscriptionSettings_ComputeType
		file    string // "" when there is none
		note    bool
	}{
		{"base", fractalv1.TranscriptionSettings_FLOAT16, "base", false},
		{"base", fractalv1.TranscriptionSettings_FLOAT32, "base", true},
		{"base", fractalv1.TranscriptionSettings_INT8, "base-q8_0", true},
		{"base", fractalv1.TranscriptionSettings_INT8_FLOAT16, "base-q8_0", true},
		{"base-q5_1", fractalv1.TranscriptionSettings_FLOAT16, "base-q5_1", false},
		{"small", fractalv1.TranscriptionSettings_FLOAT16, "small-q5_1", true},
		{"large-v3-turbo", fractalv1.TranscriptionSettings_INT8, "large-v3-turbo", true},
		// Not the turbo model under a shorter name.
		{"large-v3", fractalv1.TranscriptionSettings_INT8, "", false},
		{"tiny", fractalv1.TranscriptionSettings_FLOAT16, "", false},
	} {
		file, note, err := modelFile(dir, c.name, c.compute)
		got := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(file), "ggml-"), ".bin")
		if err != nil {
			got = ""
		}
		if got != c.file || (note != "") != c.note {
			t.Errorf("%s as %v: %q, %q, %v", c.name, c.compute, file, note, err)
		}
	}
}

func TestSpeechStream(t *testing.T) {
	streams := []*fractalv1.AudioStream{
		{StreamIndex: 1, LanguageCode: "ja"},
		{StreamIndex: 2, LanguageCode: "en", IsDefault: true},
		{StreamIndex: 3, LanguageCode: "de", Title: "Commentary"},
		{StreamIndex: 4, LanguageCode: "fr-FR"},
	}
	for code, want := range map[string]int32{"": 2, "ja": 1, "fr": 4, "de": 2, "es": 2} {
		if got := speechStream(streams, code).StreamIndex; got != want {
			t.Errorf("%q: stream %d, want %d", code, got, want)
		}
	}
	if speechStream(nil, "") != nil {
		t.Error("a stream of none")
	}
}

// As whisper-cli writes it with voice activity detection: the segments where
// they are in the film, the words where they are in the speech it kept.
const written = `{
	"result": {"language": "en"},
	"transcription": [
		{"offsets": {"from": 10020, "to": 33640}, "text": " The lazy` + "\t" + `dog.", "tokens": [
			{"text": "[_BEG_]", "offsets": {"from": 0, "to": 0}, "p": 0.9},
			{"text": " The", "offsets": {"from": 10, "to": 300}, "p": 0.8},
			{"text": " la", "offsets": {"from": 2640, "to": 2800}, "p": 0.5},
			{"text": "zy", "offsets": {"from": 2800, "to": 3010}, "p": 0.7},
			{"text": " dog", "offsets": {"from": 3010, "to": 3200}, "p": 1},
			{"text": ".", "offsets": {"from": 3480, "to": 3480}, "p": 1},
			{"text": "[_TT_1]", "offsets": {"from": 3480, "to": 3480}, "p": 0.1}
		]},
		{"offsets": {"from": 33640, "to": 33700}, "text": " [BLANK_AUDIO]", "tokens": []},
		{"offsets": {"from": 33640, "to": 37600}, "text": " It plays.", "tokens": [
			{"text": " It", "offsets": {"from": 3480, "to": 3680}, "p": 1},
			{"text": " plays", "offsets": {"from": 3700, "to": 4260}, "p": 1},
			{"text": ".", "offsets": {"from": 7470, "to": 7470}, "p": 1}
		]}
	]
}`

func TestTranscript(t *testing.T) {
	run := readWhisper(strings.NewReader("vad_segment_info: orig_start: 10.02, orig_end: 11.71, vad_start: 0.00, vad_end: 1.69\n"+
		"vad_segment_info: orig_start: 11.87, orig_end: 13.25, vad_start: 1.89, vad_end: 3.27\n"+
		"vad_segment_info: orig_start: 33.63, orig_end: 37.63, vad_start: 3.47, vad_end: 7.47\n"+
		"whisper_full_with_state: auto-detected language: en (p = 0.966650)\n"+
		"whisper_print_progress_callback: progress =  40%\n"), &strings.Builder{}, time.Minute,
		func(p *fractalv1.Progress) {
			if p.Percent != 40 || p.ProcessedDuration.AsDuration() != 24*time.Second {
				t.Errorf("progress: %v", p)
			}
		})
	spans := run.spans
	if len(spans) != 3 || run.confidence != 0.96665 {
		t.Fatalf("run: %+v", run)
	}

	words := func(filtered bool, spans []span) (segments, all []string) {
		t.Helper()
		got, err := transcriptOf([]byte(written), spans, filtered, true)
		if err != nil {
			t.Fatal(err)
		}
		if got.LanguageCode != "en" {
			t.Errorf("language %q", got.LanguageCode)
		}
		for _, s := range got.Segments {
			segments = append(segments, s.StartTime.AsDuration().String()+" "+s.EndTime.AsDuration().String()+" "+s.Text)
			for _, w := range s.Words {
				all = append(all, w.Text+"@"+w.StartTime.AsDuration().String()+"-"+w.EndTime.AsDuration().String())
			}
		}
		return segments, all
	}
	segments, all := words(true, spans)
	// The words are moved to where they are in the film, and the segments to
	// where their words are.
	if want := []string{"10.03s 13.18s The lazy\tdog.", "33.64s 34.42s It plays."}; !slices.Equal(segments, want) {
		t.Errorf("segments: %q", segments)
	}
	if want := "The@10.03s-10.32s lazy@12.62s-12.99s dog.@12.99s-13.18s It@33.64s-33.84s plays.@33.86s-34.42s"; strings.Join(all, " ") != want {
		t.Errorf("words: %v", all)
	}
	// Without the stretches, the words are moved to begin with their segment.
	segments, _ = words(true, nil)
	if !strings.HasPrefix(segments[0], "10.02s 13.21s") {
		t.Errorf("shifted: %q", segments)
	}
	// Without detection, the times are the program's.
	segments, _ = words(false, nil)
	if !strings.HasPrefix(segments[0], "10ms 3.2s") {
		t.Errorf("as written: %q", segments)
	}
	got, err := transcriptOf([]byte(written), nil, false, false)
	if err != nil || len(got.Segments[0].Words) != 0 || got.Segments[0].EndTime.AsDuration() != 3200*time.Millisecond {
		t.Errorf("without words: %v, %v", got, err)
	}
}
