package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ringmaster217/fractal/internal/config"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/media/mediatest"
)

const soundRate = 22050

// chords is so many seconds of notes that are the seed's own.
func chords(seed uint64, seconds int) []byte {
	r := rand.New(rand.NewPCG(seed, 5))
	var out []byte
	for len(out) < seconds*soundRate*2 {
		f := [3]float64{110 + r.Float64()*1700, 110 + r.Float64()*1700, 110 + r.Float64()*1700}
		for i := range soundRate / 5 * (1 + r.IntN(3)) {
			v := 0.0
			for _, hz := range f {
				v += math.Sin(2 * math.Pi * hz * float64(i) / soundRate)
			}
			out = binary.LittleEndian.AppendUint16(out, uint16(int16(v*6000)))
		}
	}
	return out[:seconds*soundRate*2]
}

// episode writes a 90 s episode: a theme of 25 s after `before` seconds of its
// own sound, and credits over black for its last 25 s.
func episode(t *testing.T, path string, seed uint64, before int) {
	t.Helper()
	sound := append(append(chords(seed, before), chords(999, 25)...), chords(seed+100, 90-25-before)...)
	raw := filepath.Join(t.TempDir(), "sound.raw")
	if err := os.WriteFile(raw, sound, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "ffmpeg", "-nostdin", "-v", "error",
		"-f", "lavfi", "-i", "testsrc=s=320x180:r=24:d=65", "-f", "lavfi", "-i", "color=black:s=320x180:r=24:d=25",
		"-f", "s16le", "-ar", fmt.Sprint(soundRate), "-ac", "1", "-i", raw,
		"-filter_complex", "[1:v]drawbox=x=100:y=80:w=80:h=8:color=white:t=fill[text];[0:v][text]concat=n=2[v]",
		"-map", "[v]", "-map", "2:a", "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "aac", "-b:a", "128k", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v\n%s", err, out)
	}
}

func TestMarkerDetection(t *testing.T) {
	mediatest.Require(t, "ffmpeg", "ffprobe", "fpcalc")
	starts := []int{5, 15}
	var shows string
	s := startWorkerServer(t, 0, func(dir string) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		shows = filepath.Join(filepath.Dir(dir), "shows")
		for i, before := range starts {
			episode(t, filepath.Join(shows, "Show", "Season 1", fmt.Sprintf("Show S01E%02d.mkv", i+1)), uint64(i+1), before)
		}
	}, func(cfg *config.Config) { cfg.FpcalcPath = "fpcalc" })

	s.call("POST", "/v1/libraries?id=shows",
		fmt.Sprintf(`{"displayName":"Shows","contentType":"TV_SHOWS","directories":[%q],"enabled":true}`, shows), nil)
	s.call("POST", "/v1/libraries/shows:scan", `{}`, nil)
	list := &fractalv1.ListTvShowsResponse{}
	episodes := &fractalv1.ListEpisodesResponse{}
	eventually(t, 30*time.Second, "the scan", func() bool {
		s.call("GET", "/v1/tvShows", "", list)
		if len(list.TvShows) != 1 {
			return false
		}
		s.call("GET", "/v1/tvShows/"+list.TvShows[0].Id+"/seasons/1/episodes", "", episodes)
		return len(episodes.Episodes) == 2
	})

	fan := &fractalv1.TranscodeFanOutResponse{}
	s.call("POST", "/v1/tvShows/"+list.TvShows[0].Id+"/seasons/1:detectMarkers", `{}`, fan)
	if fan.JobsCreated != 2 {
		t.Fatalf("fan out: %v", fan)
	}
	for _, job := range fan.TranscodeJobs {
		got := &fractalv1.TranscodeJob{}
		eventually(t, 2*time.Minute, "the job", func() bool {
			s.call("GET", "/v1/transcodeJobs/"+job.Id, "", got)
			return got.State != fractalv1.TranscodeJob_QUEUED && got.State != fractalv1.TranscodeJob_RUNNING
		})
		if got.State != fractalv1.TranscodeJob_SUCCEEDED {
			tasks := &fractalv1.ListTranscodeTasksResponse{}
			s.call("GET", "/v1/transcodeJobs/"+job.Id+"/tasks", "", tasks)
			_, log := s.get("/v1/transcodeJobs/"+job.Id+"/tasks/"+tasks.Tasks[0].Id+"/log", "Authorization", "Bearer "+s.token)
			t.Fatalf("job: %v\n%v\n%s", got, tasks, log)
		}
	}

	for i, e := range episodes.Episodes {
		markers := &fractalv1.ListMarkersResponse{}
		s.call("GET", "/v1/episodes/"+e.Id+"/markers", "", markers)
		near := func(got time.Duration, want int) bool {
			return (got - time.Duration(want)*time.Second).Abs() <= 2*time.Second
		}
		if len(markers.Markers) != 2 {
			t.Errorf("episode %d: %v", i+1, markers.Markers)
			continue
		}
		intro, credits := markers.Markers[0], markers.Markers[1]
		t.Logf("episode %d: intro %v to %v (%.2f), credits %v to %v (%.2f)", i+1, intro.StartTime.AsDuration(), intro.EndTime.AsDuration(),
			intro.Confidence, credits.StartTime.AsDuration(), credits.EndTime.AsDuration(), credits.Confidence)
		if intro.Type != fractalv1.Marker_INTRO || !near(intro.StartTime.AsDuration(), starts[i]) || !near(intro.EndTime.AsDuration(), starts[i]+25) {
			t.Errorf("episode %d: intro %v", i+1, intro)
		}
		if credits.Type != fractalv1.Marker_CREDITS || !near(credits.StartTime.AsDuration(), 65) || !near(credits.EndTime.AsDuration(), 90) {
			t.Errorf("episode %d: credits %v", i+1, credits)
		}
	}
}
