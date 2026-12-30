package worker

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// killAfter is how long a subprocess has to stop before it is killed.
const killAfter = 5 * time.Second

// Command is a subprocess run for a task: it is stopped when ctx ends, and its
// errors are written to the task's log.
func (j *Job) Command(ctx context.Context, program string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, program, args...) //nolint:gosec // The worker's own tools.
	isolate(cmd)
	cmd.WaitDelay = killAfter
	cmd.Stderr = j.Log()
	return cmd
}

// RunFFmpeg runs ffmpeg in dir, following its progress against the length of
// what it reads. args do not include the program or the progress options.
func (j *Job) RunFFmpeg(ctx context.Context, dir string, total time.Duration, args ...string) error {
	cmd := j.Command(ctx, j.Tools.FFmpeg,
		append([]string{"-hide_banner", "-nostdin", "-loglevel", "warning", "-nostats", "-progress", "pipe:1"}, args...)...)
	cmd.Dir = dir
	j.Logf("$ ffmpeg %s", strings.Join(args, " "))
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting ffmpeg: %w", err)
	}
	readProgress(out, total, j.SetProgress)
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			log, _ := j.log.snapshot()
			return fmt.Errorf("ffmpeg failed (%w): %s", err, lastLine(string(log)))
		}
		return fmt.Errorf("running ffmpeg: %w", err)
	}
	return nil
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	return s[strings.LastIndexByte(s, '\n')+1:]
}

// readProgress reads what "ffmpeg -progress" writes: blocks of key=value lines,
// each ending with a "progress" line.
func readProgress(r io.Reader, total time.Duration, report func(*fractalv1.Progress)) {
	lines := bufio.NewScanner(r)
	p := &fractalv1.Progress{}
	for lines.Scan() {
		key, value, _ := strings.Cut(strings.TrimSpace(lines.Text()), "=")
		switch key {
		case "out_time_us":
			if us, err := strconv.ParseInt(value, 10, 64); err == nil && us >= 0 {
				p.ProcessedDuration = durationpb.New(time.Duration(us) * time.Microsecond)
			}
		case "fps":
			if v, err := strconv.ParseFloat(value, 64); err == nil && v >= 0 {
				p.FramesPerSecond = v
			}
		case "speed":
			if v, err := strconv.ParseFloat(strings.TrimSuffix(value, "x"), 64); err == nil && v >= 0 {
				p.SpeedFactor = v
			}
		case "total_size":
			if v, err := strconv.ParseInt(value, 10, 64); err == nil && v >= 0 {
				p.OutputSizeBytes = v
			}
		case "progress":
			if total > 0 {
				p.TotalDuration = durationpb.New(total)
				p.Percent = int32(min(100, 100*p.ProcessedDuration.AsDuration()/total))
			}
			report(p)
		}
	}
	_, _ = io.Copy(io.Discard, r) // a line too long to scan
}
