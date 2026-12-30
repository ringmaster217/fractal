package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fractal/internal/config"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/media/mediatest"
)

// transcribe queues a job that transcribes a movie, waits for it, and returns
// the transcript and the task's log.
func (s *workerServer) transcribe(movie, override string) (*fractalv1.Transcript, string) {
	s.t.Helper()
	job := &fractalv1.TranscodeJob{}
	s.call("POST", "/v1/movies/"+movie+":transcribe", `{"transcriptionOverride":{`+override+`}}`, job)
	eventually(s.t, 3*time.Minute, "the job", func() bool {
		s.call("GET", "/v1/transcodeJobs/"+job.Id, "", job)
		return job.State != fractalv1.TranscodeJob_QUEUED && job.State != fractalv1.TranscodeJob_RUNNING
	})
	tasks := &fractalv1.ListTranscodeTasksResponse{}
	s.call("GET", "/v1/transcodeJobs/"+job.Id+"/tasks", "", tasks)
	_, log := s.get("/v1/transcodeJobs/"+job.Id+"/tasks/"+tasks.Tasks[0].Id+"/log", "Authorization", "Bearer "+s.token)
	if job.State != fractalv1.TranscodeJob_SUCCEEDED {
		s.t.Fatalf("job: %v\n%v\n%s", job, tasks, log)
	}
	out := &fractalv1.Transcript{}
	s.call("GET", "/v1/movies/"+movie+"/transcript", "", out)
	return out, string(log)
}

// formats fetches the content of a transcript in all four formats.
func (s *workerServer) formats(t *fractalv1.Transcript) map[string]string {
	s.t.Helper()
	out := map[string]string{}
	for _, format := range []string{"JSON", "VTT", "SRT", "TEXT"} {
		res, body := s.get(t.ContentPath+"?format="+format, "Authorization", "Bearer "+s.token)
		if res.StatusCode != 200 {
			s.t.Fatalf("%s: %d %s", format, res.StatusCode, body)
		}
		out[format] = string(body)
	}
	return out
}

// fakeWhisper stands in for whisper-cli: it checks what it is given and writes
// what the real program would.
const fakeWhisper = `#!/bin/sh
case "$1" in
--help) exit 0 ;;
--version) echo "whisper.cpp version: 0.0-test"; exit 0 ;;
esac
echo "args: $*" >&2
while [ $# -gt 0 ]; do
	case "$1" in
	-f) audio=$2; shift ;;
	-of) out=$2; shift ;;
	esac
	shift
done
# 16 kHz, mono, 16 bit: two seconds are a little over 64000 bytes.
[ "$(wc -c < "$audio")" -ge 64000 ] || { echo "error: failed to read audio file" >&2; exit 11; }
echo "whisper_full_with_state: auto-detected language: de (p = 0.875000)" >&2
echo "whisper_print_progress_callback: progress = 100%" >&2
cat > "$out.json" <<'JSON'
{"result":{"language":"de"},"transcription":[{"offsets":{"from":100,"to":900},"text":" Guten Tag.",
"tokens":[{"text":" Guten","offsets":{"from":100,"to":400},"p":0.9},{"text":" Tag","offsets":{"from":400,"to":900},"p":0.7},
{"text":".","offsets":{"from":900,"to":900},"p":0.5}]}]}
JSON
`

func TestTranscriptionTask(t *testing.T) {
	mediatest.Require(t, "ffmpeg", "ffprobe", "sh")
	tools := t.TempDir()
	program, models := filepath.Join(tools, "whisper-cli"), filepath.Join(tools, "models")
	if err := os.WriteFile(program, []byte(fakeWhisper), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(models, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ggml-base.bin", "ggml-silero-v6.2.0.bin"} {
		if err := os.WriteFile(filepath.Join(models, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := startWorkerServer(t, 1, func(dir string) {
		mediatest.Clip(t, filepath.Join(dir, "Talk (2000).mkv"), mediatest.Options{Audio: []mediatest.Audio{{Language: "deu"}}})
	}, func(cfg *config.Config) { cfg.WhisperCLIPath, cfg.ModelsDir = program, models })

	s.call("PATCH", "/v1/settings?updateMask=transcription.device", `{"transcription":{"device":"CPU"}}`, nil)
	got, log := s.transcribe(s.movies[0], `"computeType":"INT8"`)
	if got.State != fractalv1.Transcript_SUCCEEDED || got.LanguageCode != "de" || got.LanguageConfidence != 0.875 ||
		got.Model != "base" || got.EngineVersion != "whisper.cpp 0.0-test" || got.SegmentCount != 1 || got.WordCount != 2 {
		t.Errorf("transcript: %v", got)
	}
	for _, want := range []string{
		"-l auto", "-ojf", "-bs 5", "-ng", "--vad -vm " + filepath.Join(models, "ggml-silero-v6.2.0.bin"),
		"there is no quantized base model: compute type INT8 is not applied",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	text := s.formats(got)
	if text["TEXT"] != "Guten Tag.\n" || !strings.Contains(text["VTT"], "00:00:00.100 --> 00:00:00.900\nGuten Tag.") ||
		!strings.Contains(text["SRT"], "00:00:00,100 --> 00:00:00,900") || !strings.Contains(text["JSON"], `"Tag."`) {
		t.Errorf("content: %q", text)
	}

	// A language that is set is not detected.
	got, log = s.transcribe(s.movies[0], `"languageCode":"de-AT","wordTimestamps":false,"vadFilter":false`)
	if got.LanguageConfidence != 1 || got.HasWordTimestamps || !strings.Contains(log, "-l de ") || strings.Contains(log, "--vad") {
		t.Errorf("forced: %v\n%s", got, log)
	}
}

// TestSpeechTranscription runs the real whisper-cli on synthesized speech. It
// needs whisper-cli and espeak-ng, on PATH or named by FRACTAL_TEST_WHISPER and
// FRACTAL_TEST_ESPEAK, and a directory of models in FRACTAL_TEST_MODELS holding
// ggml-tiny.bin (a voice activity model is used if it is there too).
func TestSpeechTranscription(t *testing.T) {
	mediatest.Require(t, "ffmpeg", "ffprobe")
	tool := func(variable, name string) string {
		if p := os.Getenv(variable); p != "" {
			return p
		}
		p, err := exec.LookPath(name)
		if err != nil {
			t.Skipf("%s is not installed, and %s is not set", name, variable)
		}
		return p
	}
	whisper, espeak := tool("FRACTAL_TEST_WHISPER", "whisper-cli"), tool("FRACTAL_TEST_ESPEAK", "espeak-ng")
	models := os.Getenv("FRACTAL_TEST_MODELS")
	if _, err := os.Stat(filepath.Join(models, "ggml-tiny.bin")); models == "" || err != nil {
		t.Skip("FRACTAL_TEST_MODELS does not name a directory holding ggml-tiny.bin")
	}

	const silence = 8 // seconds before anyone speaks
	s := startWorkerServer(t, 1, func(dir string) {
		speech := filepath.Join(t.TempDir(), "speech.wav")
		if out, err := exec.CommandContext(context.Background(), espeak, "-v", "en-us", "-s", "130", "-w", speech,
			"The weather is very good today. We are going to the park to watch a film.").CombinedOutput(); err != nil {
			t.Fatalf("espeak-ng: %v\n%s", err, out)
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.CommandContext(context.Background(), "ffmpeg", "-nostdin", "-v", "error",
			"-f", "lavfi", "-i", "color=black:s=320x180:r=24", "-i", speech,
			"-af", "adelay="+strconv.Itoa(silence*1000)+":all=1", "-shortest", "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "aac",
			filepath.Join(dir, "Talk (2000).mkv")).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg: %v\n%s", err, out)
		}
	}, func(cfg *config.Config) { cfg.WhisperCLIPath, cfg.ModelsDir = whisper, models })

	got, log := s.transcribe(s.movies[0], `"model":"TINY"`)
	if got.State != fractalv1.Transcript_SUCCEEDED || got.LanguageCode != "en" || got.LanguageConfidence < 0.5 ||
		got.SegmentCount == 0 || got.WordCount < 8 || !got.HasWordTimestamps {
		t.Fatalf("transcript: %v\n%s", got, log)
	}
	text := s.formats(got)
	for _, word := range []string{"park", "watch", "film"} {
		for format, body := range text {
			if !strings.Contains(strings.ToLower(body), word) {
				t.Errorf("%s lacks %q: %q", format, word, body)
			}
		}
	}
	var content struct {
		Segments []struct {
			Words []struct{ StartTime, Text string }
		}
	}
	if err := json.Unmarshal([]byte(text["JSON"]), &content); err != nil {
		t.Fatal(err)
	}
	first := content.Segments[0].Words[0]
	t.Logf("%q; the first word, %q, at %s", text["TEXT"], first.Text, first.StartTime)
	// With the filter, the words are where they are said.
	if _, err := os.Stat(filepath.Join(models, "ggml-silero-v6.2.0.bin")); err == nil {
		at, err := time.ParseDuration(first.StartTime)
		if err != nil || at < (silence-1)*time.Second || at > (silence+2)*time.Second {
			t.Errorf("the first word is at %s, spoken from %ds", first.StartTime, silence)
		}
	}
}
