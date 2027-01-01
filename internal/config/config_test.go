package config

import (
	"bytes"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func env(vars map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		value, ok := vars[name]
		return value, ok
	}
}

func parse(t *testing.T, args []string, vars map[string]string) Config {
	t.Helper()
	cfg, err := Parse(args, env(vars), io.Discard)
	if err != nil {
		t.Fatalf("Parse(%q): %v", args, err)
	}
	return cfg
}

func TestDefaults(t *testing.T) {
	got := parse(t, nil, map[string]string{"HOME": "/home/u"})
	want := Config{
		Listen:                  ":8080",
		DataDir:                 "/home/u/.local/share/fractal",
		FFmpegPath:              "ffmpeg",
		FFprobePath:             "ffprobe",
		WhisperCLIPath:          "whisper-cli",
		FpcalcPath:              "fpcalc",
		ModelsDir:               "/home/u/.local/share/fractal/models",
		AutoUpdate:              true,
		DownloadModels:          true,
		EventConnections:        200,
		EventConnectionsPerUser: 10,
		LogLevel:                slog.LevelInfo,
		LogFormat:               "text",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestDefaultDataDir(t *testing.T) {
	tests := []struct {
		name string
		vars map[string]string
		want string // empty for an error
	}{
		{"XDG_DATA_HOME", map[string]string{"HOME": "/home/u", "XDG_DATA_HOME": "/xdg"}, "/xdg/fractal"},
		{"LOCALAPPDATA", map[string]string{"HOME": "/home/u", "LOCALAPPDATA": "/appdata"}, "/appdata/fractal"},
		{"relative XDG_DATA_HOME", map[string]string{"HOME": "/home/u", "XDG_DATA_HOME": "xdg"}, "/home/u/.local/share/fractal"},
		{"neither", nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := Parse(nil, env(tt.vars), io.Discard)
			if (err != nil) != (tt.want == "") {
				t.Fatalf("error = %v", err)
			}
			if cfg.DataDir != tt.want {
				t.Errorf("DataDir = %q, want %q", cfg.DataDir, tt.want)
			}
		})
	}
}

func TestRelativeDataDirBecomesAbsolute(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	cfg := parse(t, []string{"--data-dir", "data"}, nil)
	if want := filepath.Join(wd, "data"); cfg.DataDir != want {
		t.Errorf("DataDir = %q, want %q", cfg.DataDir, want)
	}
}

func allSettings() map[string]string {
	return map[string]string{
		"listen":           "127.0.0.1:9000",
		"data-dir":         "/srv/data",
		"browse-roots":     "/media/a/" + string(filepath.ListSeparator) + string(filepath.ListSeparator) + "/media/b/../c",
		"cors-origins":     "https://a.example, http://localhost:4200/,,*",
		"trusted-proxies":  "10.1.2.3/8, 192.168.1.1, ::1",
		"ffmpeg-path":      "/opt/ffmpeg",
		"ffprobe-path":     "/opt/ffprobe",
		"whisper-cli-path": "/opt/whisper-cli",
		"fpcalc-path":      "/opt/fpcalc",
		"models-dir":       "/opt/models",
		"tmdb-url":         "http://127.0.0.1:9/3",
		"tmdb-image-url":   "https://images.example/t",
		"update-url":       "https://mirror.example/releases",
		"auto-update":      "false",
		"download-models":  "false",
		"log-level":        "debug",
		"log-format":       "json",
	}
}

func wantAllSettings() Config {
	return Config{
		Listen:      "127.0.0.1:9000",
		DataDir:     "/srv/data",
		BrowseRoots: []string{"/media/a", "/media/c"},
		CORSOrigins: []string{"https://a.example", "http://localhost:4200", "*"},
		TrustedProxies: []netip.Prefix{
			netip.MustParsePrefix("10.0.0.0/8"),
			netip.MustParsePrefix("192.168.1.1/32"),
			netip.MustParsePrefix("::1/128"),
		},
		FFmpegPath:              "/opt/ffmpeg",
		FFprobePath:             "/opt/ffprobe",
		WhisperCLIPath:          "/opt/whisper-cli",
		FpcalcPath:              "/opt/fpcalc",
		ModelsDir:               "/opt/models",
		TMDBURL:                 "http://127.0.0.1:9/3",
		TMDBImageURL:            "https://images.example/t",
		UpdateURL:               "https://mirror.example/releases",
		EventConnections:        200,
		EventConnectionsPerUser: 10,
		LogLevel:                slog.LevelDebug,
		LogFormat:               "json",
	}
}

func TestFlags(t *testing.T) {
	var args []string
	for name, value := range allSettings() {
		args = append(args, "--"+name+"="+value)
	}
	if got, want := parse(t, args, nil), wantAllSettings(); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestEnv(t *testing.T) {
	vars := map[string]string{}
	for name, value := range allSettings() {
		vars[envName(name)] = value
	}
	if got, want := parse(t, nil, vars), wantAllSettings(); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestFlagBeatsEnv(t *testing.T) {
	cfg := parse(t,
		[]string{"--listen", ":1", "--browse-roots", "/flag"},
		map[string]string{"HOME": "/h", "FRACTAL_LISTEN": "not an address", "FRACTAL_BROWSE_ROOTS": "/env"})
	if cfg.Listen != ":1" {
		t.Errorf("Listen = %q", cfg.Listen)
	}
	if want := []string{"/flag"}; !reflect.DeepEqual(cfg.BrowseRoots, want) {
		t.Errorf("BrowseRoots = %q, want %q", cfg.BrowseRoots, want)
	}
}

func TestEmptyEnvIgnored(t *testing.T) {
	cfg := parse(t, nil, map[string]string{"HOME": "/h", "FRACTAL_LISTEN": "", "FRACTAL_LOG_FORMAT": ""})
	if cfg.Listen != ":8080" || cfg.LogFormat != "text" {
		t.Errorf("got %+v", cfg)
	}
}

func TestRepeatedListFlag(t *testing.T) {
	cfg := parse(t, []string{"--data-dir", "/d", "--browse-roots", "/a", "--browse-roots", "/b"}, nil)
	if want := []string{"/a", "/b"}; !reflect.DeepEqual(cfg.BrowseRoots, want) {
		t.Errorf("BrowseRoots = %q, want %q", cfg.BrowseRoots, want)
	}
}

func TestInvalidValues(t *testing.T) {
	tests := []struct{ name, value string }{
		{"listen", "8080"},
		{"browse-roots", "relative/dir"},
		{"cors-origins", "example.com"},
		{"cors-origins", "ftp://example.com"},
		{"cors-origins", "https://"},
		{"cors-origins", "https://:443"},
		{"cors-origins", "https://example.com/path"},
		{"cors-origins", "https://example.com?q=1"},
		{"cors-origins", "https://example.com?"},
		{"cors-origins", "https://example.com#f"},
		{"cors-origins", "https://user@example.com"},
		{"cors-origins", "https://example.com:port"},
		{"cors-origins", "https://example.com:"},
		{"trusted-proxies", "example.com"},
		{"trusted-proxies", "10.0.0.0/33"},
		{"trusted-proxies", "fe80::1%eth0"},
		{"log-level", "loud"},
		{"log-format", "xml"},
		{"tmdb-url", "themoviedb.org"},
		{"tmdb-image-url", "file:///pictures"},
	}
	for _, tt := range tests {
		t.Run(tt.name+" "+tt.value, func(t *testing.T) {
			var out bytes.Buffer
			_, err := Parse([]string{"--data-dir", "/d", "--" + tt.name, tt.value}, env(nil), &out)
			if err == nil || !strings.Contains(err.Error(), "-"+tt.name) {
				t.Errorf("flag: error = %v, want one naming -%s", err, tt.name)
			}
			if out.Len() != 0 {
				t.Errorf("flag: wrote %q", out.String())
			}

			name := envName(tt.name)
			_, err = Parse(nil, env(map[string]string{"HOME": "/h", name: tt.value}), io.Discard)
			if err == nil || !strings.Contains(err.Error(), name) {
				t.Errorf("env: error = %v, want one naming %s", err, name)
			}
		})
	}
}

func TestBadArguments(t *testing.T) {
	for _, args := range [][]string{{"extra"}, {"--unknown"}, {"--data-dir", ""}, {"--ffmpeg-path", ""}} {
		if _, err := Parse(args, env(map[string]string{"HOME": "/h"}), io.Discard); err == nil {
			t.Errorf("Parse(%q) succeeded", args)
		}
	}
}

func TestHelp(t *testing.T) {
	var out bytes.Buffer
	_, err := Parse([]string{"-h"}, env(nil), &out)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("error = %v, want flag.ErrHelp", err)
	}
	for name := range allSettings() {
		for _, want := range []string{"-" + name, envName(name)} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("help does not mention %s", want)
			}
		}
	}
}
