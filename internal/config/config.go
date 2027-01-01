// Package config reads the server's start-up configuration from command-line
// flags and FRACTAL_* environment variables.
package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
)

// Config is the start-up configuration of the server.
type Config struct {
	Listen         string
	DataDir        string   // absolute
	BrowseRoots    []string // absolute and cleaned
	CORSOrigins    []string
	TrustedProxies []netip.Prefix
	FFmpegPath     string
	FFprobePath    string
	WhisperCLIPath string
	FpcalcPath     string
	ModelsDir      string // whisper.cpp models of the built-in worker; absolute
	DownloadModels bool   // the built-in worker may fetch a model it lacks
	TMDBURL        string // "" = themoviedb.org's API
	TMDBImageURL   string // "" = themoviedb.org's pictures
	UpdateURL      string // of the releases; "" = Fractal's on GitHub
	AutoUpdate     bool   // false never installs unasked, whatever the settings say
	// The limits of the event WebSocket (spec 11.7).
	EventConnections        int
	EventConnectionsPerUser int
	LogLevel                slog.Level
	LogFormat               string // "text" or "json"
}

// Parse reads the configuration of "fractal serve". A flag wins over its
// environment variable, which wins over the default. Empty environment
// variables are ignored.
//
// When args ask for help, Parse writes it to out and returns flag.ErrHelp.
// Nothing else is written; other errors are only returned.
func Parse(args []string, lookupEnv func(string) (string, bool), out io.Writer) (Config, error) {
	cfg := Config{
		Listen:         ":8080",
		FFmpegPath:     "ffmpeg",
		FFprobePath:    "ffprobe",
		WhisperCLIPath: "whisper-cli",
		FpcalcPath:     "fpcalc",
		LogLevel:       slog.LevelInfo,
		LogFormat:      "text",

		AutoUpdate:              true,
		DownloadModels:          true,
		EventConnections:        200,
		EventConnectionsPerUser: 10,
	}

	fs := flag.NewFlagSet("fractal serve", flag.ContinueOnError)
	// The flag package would print parse errors itself, and the caller prints
	// them too.
	fs.SetOutput(io.Discard)

	define := func(name, usage string, value flag.Value) {
		fs.Var(value, name, fmt.Sprintf("%s (env %s)", usage, envName(name)))
	}
	define("listen", "`address` to listen on", &stringValue{&cfg.Listen, checkListen})
	define("data-dir", "`directory` for the database and other server data (default $XDG_DATA_HOME/fractal or ~/.local/share/fractal; %LOCALAPPDATA%\\fractal on Windows)",
		&stringValue{&cfg.DataDir, checkNotEmpty})
	define("browse-roots", fmt.Sprintf("`directories` clients may browse, separated by %q; none if unset", filepath.ListSeparator),
		&listValue[string]{&cfg.BrowseRoots, filepath.SplitList, parseBrowseRoot})
	define("cors-origins", "comma-separated `origins` allowed to call the API from a browser, or *; same origin only if unset",
		&listValue[string]{&cfg.CORSOrigins, splitComma, parseOrigin})
	define("trusted-proxies", "comma-separated `CIDRs` or addresses of proxies whose X-Forwarded-* headers are believed",
		&listValue[netip.Prefix]{&cfg.TrustedProxies, splitComma, parseProxy})
	define("ffmpeg-path", "ffmpeg `program`", &stringValue{&cfg.FFmpegPath, checkNotEmpty})
	define("ffprobe-path", "ffprobe `program`", &stringValue{&cfg.FFprobePath, checkNotEmpty})
	define("whisper-cli-path", "whisper.cpp `program`", &stringValue{&cfg.WhisperCLIPath, checkNotEmpty})
	define("fpcalc-path", "Chromaprint fpcalc `program`", &stringValue{&cfg.FpcalcPath, checkNotEmpty})
	define("models-dir", "`directory` of whisper.cpp models for the built-in worker (default <data-dir>/models)",
		&stringValue{&cfg.ModelsDir, checkNotEmpty})
	fs.BoolVar(&cfg.DownloadModels, "download-models", cfg.DownloadModels,
		"let the built-in worker fetch a whisper.cpp model it lacks from Hugging Face (env "+envName("download-models")+")")
	define("tmdb-url", "`URL` of the TMDB API, for a mirror or a test (default themoviedb.org's)",
		&stringValue{&cfg.TMDBURL, checkHTTPURL})
	define("tmdb-image-url", "`URL` that TMDB's picture paths are under (default themoviedb.org's)",
		&stringValue{&cfg.TMDBImageURL, checkHTTPURL})
	fs.BoolVar(&cfg.AutoUpdate, "auto-update", cfg.AutoUpdate,
		"install new releases as the settings say; false only reports them (env "+envName("auto-update")+")")
	define("update-url", "`URL` of the releases to update from, for a mirror or a test (default Fractal's on GitHub)",
		&stringValue{&cfg.UpdateURL, checkHTTPURL})
	define("event-connections", "most `number` of event WebSockets at once", &countValue{&cfg.EventConnections})
	define("event-connections-per-user", "most `number` of event WebSockets of one user", &countValue{&cfg.EventConnectionsPerUser})
	define("log-level", "minimum `level` to log: debug, info, warn or error", &levelValue{&cfg.LogLevel})
	define("log-format", "log `format`: text or json", &stringValue{&cfg.LogFormat, checkLogFormat})

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(out)
			_, _ = fmt.Fprintf(out, "Usage of %s:\n", fs.Name())
			fs.PrintDefaults()
		}
		return Config{}, err
	}
	if fs.NArg() > 0 {
		return Config{}, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if err := applyEnv(fs, lookupEnv); err != nil {
		return Config{}, err
	}

	if cfg.DataDir == "" {
		dir, err := defaultDataDir(lookupEnv)
		if err != nil {
			return Config{}, err
		}
		cfg.DataDir = dir
	}
	dir, err := filepath.Abs(cfg.DataDir)
	if err != nil {
		return Config{}, fmt.Errorf("data directory %q: %w", cfg.DataDir, err)
	}
	cfg.DataDir = dir
	if cfg.ModelsDir == "" {
		cfg.ModelsDir = filepath.Join(dir, "models")
	}
	if cfg.ModelsDir, err = filepath.Abs(cfg.ModelsDir); err != nil {
		return Config{}, fmt.Errorf("models directory %q: %w", cfg.ModelsDir, err)
	}
	return cfg, nil
}

// applyEnv sets every flag not given on the command line from its environment
// variable.
func applyEnv(fs *flag.FlagSet, lookupEnv func(string) (string, bool)) error {
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })

	var errs []error
	fs.VisitAll(func(f *flag.Flag) {
		if given[f.Name] {
			return
		}
		name := envName(f.Name)
		if value, ok := lookupEnv(name); ok && value != "" {
			if err := fs.Set(f.Name, value); err != nil {
				errs = append(errs, fmt.Errorf("invalid value %q for %s: %w", value, name, err))
			}
		}
	})
	return errors.Join(errs...)
}

func envName(flagName string) string {
	return "FRACTAL_" + strings.ToUpper(strings.ReplaceAll(flagName, "-", "_"))
}

func defaultDataDir(lookupEnv func(string) (string, bool)) (string, error) {
	// The XDG specification says to ignore relative paths.
	if dir, _ := lookupEnv("XDG_DATA_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "fractal"), nil
	}
	// Set on Windows, where HOME usually is not.
	if dir, _ := lookupEnv("LOCALAPPDATA"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "fractal"), nil
	}
	if home, _ := lookupEnv("HOME"); home != "" {
		return filepath.Join(home, ".local", "share", "fractal"), nil
	}
	return "", errors.New("no default data directory: HOME is not set; use --data-dir or FRACTAL_DATA_DIR")
}

// stringValue is a string flag checked as it is set.
type stringValue struct {
	dst   *string
	check func(string) error
}

func (v *stringValue) String() string {
	if v.dst == nil {
		return ""
	}
	return *v.dst
}

func (v *stringValue) Set(s string) error {
	if err := v.check(s); err != nil {
		return err
	}
	*v.dst = s
	return nil
}

func checkHTTPURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("must be an http or https URL")
	}
	return nil
}

// listValue is a flag holding a list. It may be repeated, and each value may
// hold several items.
type listValue[T any] struct {
	dst   *[]T
	split func(string) []string
	parse func(string) (T, error)
}

// String is empty so that help shows no default: every list starts empty.
func (v *listValue[T]) String() string { return "" }

func (v *listValue[T]) Set(s string) error {
	for _, item := range v.split(s) {
		if item == "" {
			continue
		}
		parsed, err := v.parse(item)
		if err != nil {
			return err
		}
		*v.dst = append(*v.dst, parsed)
	}
	return nil
}

// countValue is a flag holding a positive number.
type countValue struct{ dst *int }

func (v *countValue) String() string {
	if v.dst == nil {
		return ""
	}
	return strconv.Itoa(*v.dst)
}

func (v *countValue) Set(s string) error {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return errors.New("must be a number, 1 or more")
	}
	*v.dst = n
	return nil
}

type levelValue struct{ dst *slog.Level }

func (v *levelValue) String() string {
	if v.dst == nil {
		return ""
	}
	return strings.ToLower(v.dst.String())
}

func (v *levelValue) Set(s string) error { return v.dst.UnmarshalText([]byte(s)) }

func splitComma(s string) []string {
	items := strings.Split(s, ",")
	for i := range items {
		items[i] = strings.TrimSpace(items[i])
	}
	return items
}

func checkNotEmpty(s string) error {
	if s == "" {
		return errors.New("must not be empty")
	}
	return nil
}

func checkListen(s string) error {
	_, _, err := net.SplitHostPort(s)
	return err
}

func checkLogFormat(s string) error {
	if s != "text" && s != "json" {
		return errors.New(`must be "text" or "json"`)
	}
	return nil
}

// parseBrowseRoot does not check that the directory exists: it may be on a
// drive that is not mounted yet.
func parseBrowseRoot(s string) (string, error) {
	if !filepath.IsAbs(s) {
		return "", fmt.Errorf("browse root %q is not an absolute path", s)
	}
	return filepath.Clean(s), nil
}

func parseOrigin(s string) (string, error) {
	if s == "*" {
		return s, nil
	}
	u, err := url.Parse(strings.TrimSuffix(s, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.Path != "" || strings.HasSuffix(u.Host, ":") || strings.ContainsAny(s, "?#") {
		return "", fmt.Errorf("origin %q is not * or http(s)://host[:port]", s)
	}
	return u.Scheme + "://" + u.Host, nil
}

// parseProxy accepts a CIDR block or a single address.
func parseProxy(s string) (netip.Prefix, error) {
	if addr, err := netip.ParseAddr(s); err == nil && addr.Zone() == "" {
		return netip.PrefixFrom(addr, addr.BitLen()), nil
	}
	prefix, err := netip.ParsePrefix(s)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("%q is not an IP address or CIDR block", s)
	}
	return prefix.Masked(), nil
}
