package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Worker is the start-up configuration of "fractal worker".
type Worker struct {
	Server         string // the server's base URL
	Token          string // a registration or enrollment token; do not log it
	Name           string
	MaxTasks       int
	WorkDir        string // absolute
	ModelsDir      string // absolute
	DownloadModels bool   // fetch a whisper.cpp model that is not there
	Takeover       bool
	FFmpegPath     string
	FFprobePath    string
	WhisperCLIPath string
	FpcalcPath     string
	GPUDevices     string // render nodes, CUDA numbers and amd:N adapters, comma-separated; "" = all
	AutoUpdate     bool   // move to the server's release
	UpdateURL      string // of the releases; "" = Fractal's on GitHub
	LogLevel       slog.Level
	LogFormat      string // "text" or "json"
}

// ParseWorker reads the configuration of "fractal worker", as Parse does that
// of the server.
func ParseWorker(args []string, lookupEnv func(string) (string, bool), out io.Writer) (Worker, error) {
	cfg := Worker{
		MaxTasks: 1, FFmpegPath: "ffmpeg", FFprobePath: "ffprobe", WhisperCLIPath: "whisper-cli",
		FpcalcPath: "fpcalc", LogLevel: slog.LevelInfo, LogFormat: "text", AutoUpdate: true,
		DownloadModels: true,
	}
	var tokenFile string

	fs := flag.NewFlagSet("fractal worker", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	define := func(name, usage string, value flag.Value) {
		fs.Var(value, name, fmt.Sprintf("%s (env %s)", usage, envName(name)))
	}
	define("server", "`URL` of the server, such as http://fractal.lan:8080", &stringValue{&cfg.Server, checkServer})
	define("token", "registration or enrollment `token`; prefer the environment or --token-file, which others cannot see",
		&secretValue{&cfg.Token})
	define("token-file", "`file` holding the token", &stringValue{&tokenFile, checkNotEmpty})
	define("name", "display `name` of an ephemeral worker (default the host name)", &stringValue{&cfg.Name, checkNotEmpty})
	define("max-tasks", "`number` of tasks run at once", &countValue{&cfg.MaxTasks})
	define("work-dir", "`directory` for downloads and work in progress (default $XDG_CACHE_HOME/fractal-worker or ~/.cache/fractal-worker; %LOCALAPPDATA%\\fractal-worker on Windows)",
		&stringValue{&cfg.WorkDir, checkNotEmpty})
	define("models-dir", "`directory` of whisper.cpp models (default <work-dir>/models)", &stringValue{&cfg.ModelsDir, checkNotEmpty})
	fs.BoolVar(&cfg.DownloadModels, "download-models", cfg.DownloadModels,
		"fetch a whisper.cpp model that is not there from Hugging Face (env "+envName("download-models")+")")
	fs.BoolVar(&cfg.Takeover, "takeover", false,
		"replace a session of this persistent worker that the server thinks is alive (env "+envName("takeover")+")")
	fs.BoolVar(&cfg.AutoUpdate, "auto-update", cfg.AutoUpdate,
		"replace this program with the release the server runs (env "+envName("auto-update")+")")
	define("update-url", "`URL` of the releases to update from, for a mirror or a test (default Fractal's on GitHub)",
		&stringValue{&cfg.UpdateURL, checkHTTPURL})
	define("ffmpeg-path", "ffmpeg `program`", &stringValue{&cfg.FFmpegPath, checkNotEmpty})
	define("ffprobe-path", "ffprobe `program`", &stringValue{&cfg.FFprobePath, checkNotEmpty})
	define("whisper-cli-path", "whisper.cpp `program`", &stringValue{&cfg.WhisperCLIPath, checkNotEmpty})
	define("fpcalc-path", "Chromaprint fpcalc `program`", &stringValue{&cfg.FpcalcPath, checkNotEmpty})
	define("gpu-devices", "GPUs to use, preferred first: a comma-separated `list` of render nodes such as /dev/dri/renderD128, NVIDIA GPU numbers such as 0, and on Windows AMD adapter numbers such as amd:0 (default every render node and AMD adapter, and NVIDIA GPU 0)",
		&stringValue{&cfg.GPUDevices, checkDevices})
	define("log-level", "minimum `level` to log: debug, info, warn or error", &levelValue{&cfg.LogLevel})
	define("log-format", "log `format`: text or json", &stringValue{&cfg.LogFormat, checkLogFormat})

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(out)
			_, _ = fmt.Fprintf(out, "Usage of %s:\n", fs.Name())
			fs.PrintDefaults()
		}
		return Worker{}, err
	}
	if fs.NArg() > 0 {
		// Not quoted: it may be the token, mistyped.
		return Worker{}, errors.New("unexpected argument")
	}
	if err := applyEnv(fs, lookupEnv); err != nil {
		return Worker{}, err
	}

	if cfg.Server == "" {
		return Worker{}, errors.New("--server or FRACTAL_SERVER is required")
	}
	if cfg.Token == "" && tokenFile != "" {
		data, err := os.ReadFile(tokenFile)
		if err != nil {
			return Worker{}, fmt.Errorf("token file: %w", err)
		}
		cfg.Token = strings.TrimSpace(string(data))
	}
	if cfg.Token == "" {
		return Worker{}, errors.New("--token, --token-file or FRACTAL_TOKEN is required")
	}
	if cfg.Name == "" {
		cfg.Name, _ = os.Hostname()
	}
	if cfg.WorkDir == "" {
		dir, err := defaultWorkDir(lookupEnv)
		if err != nil {
			return Worker{}, err
		}
		cfg.WorkDir = dir
	}
	var err error
	if cfg.WorkDir, err = filepath.Abs(cfg.WorkDir); err != nil {
		return Worker{}, fmt.Errorf("work directory: %w", err)
	}
	if cfg.ModelsDir == "" {
		cfg.ModelsDir = filepath.Join(cfg.WorkDir, "models")
	}
	if cfg.ModelsDir, err = filepath.Abs(cfg.ModelsDir); err != nil {
		return Worker{}, fmt.Errorf("models directory: %w", err)
	}
	return cfg, nil
}

func defaultWorkDir(lookupEnv func(string) (string, bool)) (string, error) {
	if dir, _ := lookupEnv("XDG_CACHE_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "fractal-worker"), nil
	}
	if dir, _ := lookupEnv("LOCALAPPDATA"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "fractal-worker"), nil
	}
	if home, _ := lookupEnv("HOME"); home != "" {
		return filepath.Join(home, ".cache", "fractal-worker"), nil
	}
	return "", errors.New("no default work directory: HOME is not set; use --work-dir or FRACTAL_WORK_DIR")
}

func checkDevices(s string) error {
	for _, d := range strings.Split(s, ",") {
		d = strings.TrimSpace(d)
		if n, amd := strings.CutPrefix(d, "amd:"); amd {
			if _, err := strconv.ParseUint(n, 10, 8); err != nil {
				return fmt.Errorf("%q is not an AMD adapter number such as amd:0", "amd:"+n)
			}
			continue
		}
		if _, err := strconv.ParseUint(d, 10, 16); err != nil && !strings.HasPrefix(d, "/") {
			return fmt.Errorf("%q is not a render node such as /dev/dri/renderD128, an NVIDIA GPU number or an AMD adapter such as amd:0", d)
		}
	}
	return nil
}

// checkServer does not quote the URL in its error, which may hold a password.
func checkServer(s string) error {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" {
		return errors.New("must be http://host[:port] or https://host[:port]")
	}
	return nil
}

// secretValue is a flag whose value help never shows.
type secretValue struct{ dst *string }

func (v *secretValue) String() string { return "" }

func (v *secretValue) Set(s string) error { *v.dst = strings.TrimSpace(s); return nil }
