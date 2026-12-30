package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/ringmaster217/fractal/internal/config"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/media/mediatest"
	"github.com/ringmaster217/fractal/internal/worker"
)

// testWorkerEnv, when set, makes the test binary be "fractal worker" with the
// test task type: "finish" completes tasks, "hang" never does.
const testWorkerEnv = "FRACTAL_TEST_WORKER"

func TestMain(m *testing.M) {
	if mode := os.Getenv(testWorkerEnv); mode != "" {
		handlers = testHandlers(mode)
		os.Exit(run(context.Background(), []string{"worker"}, os.LookupEnv, os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

// testHandlers stand in for trickplay with a task that does next to nothing:
// it reads the source and writes one small file.
func testHandlers(mode string) func() worker.Handlers {
	return func() worker.Handlers {
		return worker.Handlers{fractalv1.TranscodeTask_TRICKPLAY: func(ctx context.Context, job *worker.Job) (
			*fractalv1.CompleteLeaseRequest, error,
		) {
			source, err := job.Source(ctx)
			if err != nil {
				return nil, err
			}
			info, err := os.Stat(source)
			if err != nil {
				return nil, err
			}
			job.Logf("source of %d bytes", info.Size())
			if mode == "hang" {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			dir, err := job.OutputDir(ctx)
			if err != nil {
				return nil, err
			}
			if err := os.MkdirAll(filepath.Join(dir, "320"), 0o755); err != nil {
				return nil, err
			}
			job.SetProgress(&fractalv1.Progress{Percent: 50})
			// A sheet the server takes, with the size of the source after the
			// picture, which a reader passes over.
			var sheet bytes.Buffer
			if err := jpeg.Encode(&sheet, image.NewGray(image.Rect(0, 0, 3200, 1800)), nil); err != nil {
				return nil, err
			}
			fmt.Fprint(&sheet, "source:", info.Size())
			if err := os.WriteFile(filepath.Join(dir, "320", "sheet-0.jpg"), sheet.Bytes(), 0o644); err != nil {
				return nil, err
			}
			return &fractalv1.CompleteLeaseRequest{
				Output: &fractalv1.CompleteLeaseRequest_TrickplayOutput{TrickplayOutput: &fractalv1.TrickplaySet{}},
			}, nil
		}}
	}
}

type workerServer struct {
	t           *testing.T
	url, token  string
	output      string
	movies      []string
	sourceBytes int64
}

// call makes a request that must succeed, decoding the answer into out.
func (s *workerServer) call(method, path, body string, out proto.Message) string {
	s.t.Helper()
	res, err := send(s.t, method, s.url+path, s.token, body)
	if err != nil || strings.HasPrefix(res, `{"error"`) {
		s.t.Fatalf("%s %s = %q, %v", method, path, res, err)
	}
	if out != nil {
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(res), out); err != nil {
			s.t.Fatalf("%s %s = %q: %v", method, path, res, err)
		}
	}
	return res
}

func eventually(t *testing.T, within time.Duration, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(within); !done(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// startWorkerServer runs a server with a storage location and the movies that
// makeMedia puts in a directory.
func startWorkerServer(t *testing.T, count int, makeMedia func(dir string), configure ...func(*config.Config)) *workerServer {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	media, output := filepath.Join(root, "media"), filepath.Join(root, "output")
	makeMedia(media)
	if err := os.MkdirAll(output, 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := config.Config{
		Listen: "127.0.0.1:0", DataDir: filepath.Join(t.TempDir(), "data"), BrowseRoots: []string{root},
		FFmpegPath: "ffmpeg", FFprobePath: "ffprobe",
	}
	for _, f := range configure {
		f(&cfg)
	}
	url, stop := startServer(t, cfg)
	t.Cleanup(func() {
		if err := stop(); err != nil {
			t.Error(err)
		}
	})
	waitReady(t, url)
	s := &workerServer{t: t, url: url, token: setupOwner(t, url), output: output}
	s.call("PATCH", "/v1/settings?updateMask=workers.heartbeatInterval,workers.leaseDuration",
		`{"workers":{"heartbeatInterval":"1s","leaseDuration":"10s"}}`, nil)
	s.call("POST", "/v1/storageLocations?id=disk", fmt.Sprintf(`{"path":%q,"enabled":true}`, output), nil)
	s.call("POST", "/v1/libraries?id=films",
		fmt.Sprintf(`{"displayName":"Films","contentType":"MOVIES","directories":[%q],"enabled":true}`, media), nil)
	s.call("POST", "/v1/libraries/films:scan", `{}`, nil)
	eventually(t, 30*time.Second, "the scan", func() bool {
		movies := &fractalv1.ListMoviesResponse{}
		s.call("GET", "/v1/movies?orderBy=sortTitle", "", movies)
		s.movies = nil
		for _, m := range movies.Movies {
			s.movies = append(s.movies, m.Id)
		}
		return len(s.movies) == count
	})
	return s
}

// queue makes a job for a movie and returns its trickplay task's path.
func (s *workerServer) queue(movie string) string {
	s.t.Helper()
	job := &fractalv1.TranscodeJob{}
	s.call("POST", "/v1/transcodeJobs", fmt.Sprintf(
		`{"movieId":%q,"includeTrickplay":true,"includeTranscription":false,"includeMarkerDetection":false}`, movie), job)
	tasks := &fractalv1.ListTranscodeTasksResponse{}
	s.call("GET", "/v1/transcodeJobs/"+job.Id+"/tasks?filter=type+%3D+TRICKPLAY", "", tasks)
	if len(tasks.Tasks) != 1 {
		s.t.Fatalf("tasks: %v", tasks)
	}
	return "/v1/transcodeJobs/" + job.Id + "/tasks/" + tasks.Tasks[0].Id
}

func (s *workerServer) task(path string) *fractalv1.TranscodeTask {
	s.t.Helper()
	task := &fractalv1.TranscodeTask{}
	s.call("GET", path, "", task)
	return task
}

func (s *workerServer) waitTask(path string, within time.Duration, what string, ok func(*fractalv1.TranscodeTask) bool) *fractalv1.TranscodeTask {
	s.t.Helper()
	var task *fractalv1.TranscodeTask
	eventually(s.t, within, what, func() bool {
		task = s.task(path)
		return ok(task)
	})
	return task
}

func succeeded(t *fractalv1.TranscodeTask) bool { return t.State == fractalv1.TranscodeTask_SUCCEEDED }

func held(t *fractalv1.TranscodeTask) bool {
	return t.State == fractalv1.TranscodeTask_LEASED || t.State == fractalv1.TranscodeTask_RUNNING
}

// checkOutput looks for what the test task makes, where delivery would.
func (s *workerServer) checkOutput(task *fractalv1.TranscodeTask) {
	s.t.Helper()
	got, err := os.ReadFile(filepath.Join(s.output, filepath.FromSlash(task.OutputPath), "320", "sheet-0.jpg"))
	if err != nil || !strings.HasSuffix(string(got), fmt.Sprint("source:", s.sourceBytes)) {
		s.t.Errorf("output of %d bytes, %v", len(got), err)
	}
}

// startRemote runs "fractal worker" in a process of its own.
func (s *workerServer) startRemote(mode, token string, extra ...string) (cmd *exec.Cmd, exited <-chan error) {
	s.t.Helper()
	cmd = exec.CommandContext(context.Background(), os.Args[0])
	cmd.Env = append(os.Environ(), append(extra, testWorkerEnv+"="+mode, "FRACTAL_SERVER="+s.url, "FRACTAL_TOKEN="+token,
		"FRACTAL_WORK_DIR="+s.t.TempDir())...)
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	done := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		done <- cmd.Wait()
		close(finished)
	}()
	s.t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-finished
		if s.t.Failed() {
			s.t.Logf("worker output:\n%s", out.String())
		}
	})
	return cmd, done
}

func TestWorkers(t *testing.T) {
	mediatest.Require(t, "ffmpeg", "ffprobe")
	previous := handlers
	handlers = testHandlers("finish")
	t.Cleanup(func() { handlers = previous })
	var sourceBytes int64
	s := startWorkerServer(t, 3, func(dir string) {
		clip := filepath.Join(dir, "First (2000).mkv")
		mediatest.Clip(t, clip, mediatest.Options{})
		mediatest.Copy(t, clip, filepath.Join(dir, "Second (2001).mkv"))
		mediatest.Copy(t, clip, filepath.Join(dir, "Third (2002).mkv"))
		info, err := os.Stat(clip)
		if err != nil {
			t.Fatal(err)
		}
		sourceBytes = info.Size()
	})
	s.sourceBytes = sourceBytes

	// The built-in worker, which reads and writes the disk itself.
	path := s.queue(s.movies[0])
	task := s.waitTask(path, 30*time.Second, "the built-in worker", succeeded)
	if task.AssignedWorkerId != "w_builtin" || task.LogPath == "" {
		t.Errorf("task: %v", task)
	}
	s.checkOutput(task)
	builtin := &fractalv1.Worker{}
	s.call("GET", "/v1/workers/w_builtin", "", builtin)
	if !builtin.IsBuiltinWorker || !builtin.Capabilities.GetSupportsTrickplay() || builtin.Capabilities.GetSupportsRendition() ||
		builtin.Stats.GetTasksSucceeded() != 1 {
		t.Errorf("built-in: %v", builtin)
	}
	s.call("PATCH", "/v1/settings?updateMask=workers.enableBuiltinWorker", `{"workers":{"enableBuiltinWorker":false}}`, nil)
	eventually(t, 10*time.Second, "the built-in worker to leave", func() bool {
		s.call("GET", "/v1/workers/w_builtin", "", builtin)
		return builtin.State == fractalv1.Worker_OFFLINE
	})

	// A remote worker, which gets everything over HTTP.
	created := &fractalv1.CreatePersistentWorkerResponse{}
	s.call("POST", "/v1/workers?id=remote", `{}`, created)
	cmd, exited := s.startRemote("finish", created.RegistrationToken)
	path = s.queue(s.movies[1])
	task = s.waitTask(path, 30*time.Second, "the remote worker", succeeded)
	if task.AssignedWorkerId != "remote" {
		t.Errorf("task: %v", task)
	}
	s.checkOutput(task)
	if log := s.call("GET", path+"/log", "", nil); !strings.Contains(log, "source of") {
		t.Errorf("log: %q", log)
	}
	stopRemote := func(cmd *exec.Cmd, exited <-chan error, sig syscall.Signal) {
		t.Helper()
		if err := cmd.Process.Signal(sig); err != nil {
			t.Fatal(err)
		}
		var killed *exec.ExitError
		if err := wait(t, exited); sig != syscall.SIGKILL && err != nil || sig == syscall.SIGKILL && !errors.As(err, &killed) {
			t.Errorf("the worker exited with %v", err)
		}
	}
	stopRemote(cmd, exited, syscall.SIGTERM)

	// Killed outright, it says nothing: the lease runs out and the task is
	// queued again, an attempt spent.
	cmd, exited = s.startRemote("hang", created.RegistrationToken)
	path = s.queue(s.movies[2])
	s.waitTask(path, 30*time.Second, "a lease", held)
	stopRemote(cmd, exited, syscall.SIGKILL)
	task = s.waitTask(path, 30*time.Second, "the lease to run out", func(t *fractalv1.TranscodeTask) bool {
		return t.State == fractalv1.TranscodeTask_QUEUED
	})
	if task.AttemptCount != 1 {
		t.Errorf("after a kill: %v", task)
	}

	// Asked to stop, it gives the task back without spending one.
	cmd, exited = s.startRemote("hang", created.RegistrationToken, "FRACTAL_TAKEOVER=true")
	s.waitTask(path, 30*time.Second, "a second lease", held)
	stopRemote(cmd, exited, syscall.SIGTERM)
	task = s.task(path)
	if task.State != fractalv1.TranscodeTask_QUEUED || task.AttemptCount != 1 {
		t.Errorf("after SIGTERM: %v", task)
	}
	remote := &fractalv1.Worker{}
	s.call("GET", "/v1/workers/remote", "", remote)
	if remote.State != fractalv1.Worker_OFFLINE {
		t.Errorf("remote: %v", remote)
	}
}
