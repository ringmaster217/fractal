package config

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestParseWorker(t *testing.T) {
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte("wet_secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ParseWorker([]string{"--server", "http://host:8080", "--token-file", file},
		env(map[string]string{"HOME": "/home/u", "FRACTAL_MAX_TASKS": "3", "FRACTAL_TAKEOVER": "true"}), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if got.Token != "wet_secret" || got.MaxTasks != 3 || !got.Takeover || got.WorkDir != "/home/u/.cache/fractal-worker" ||
		got.ModelsDir != "/home/u/.cache/fractal-worker/models" || !got.AutoUpdate || got.UpdateURL != "" || !got.DownloadModels {
		t.Errorf("got %+v", got)
	}
	for name, args := range map[string][]string{
		"no server":  {"--token", "t"},
		"no token":   {"--server", "http://host"},
		"bad server": {"--server", "ftp://host", "--token", "t"},
		"bad count":  {"--server", "http://host", "--token", "t", "--max-tasks", "0"},
		"argument":   {"--server", "http://host", "--token", "t", "extra"},
	} {
		if _, err := ParseWorker(args, env(map[string]string{"HOME": "/home/u"}), io.Discard); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestParseWorkerUpdates(t *testing.T) {
	got, err := ParseWorker([]string{"--server", "http://host:8080", "--token", "t"}, env(map[string]string{
		"HOME": "/home/u", "FRACTAL_AUTO_UPDATE": "false", "FRACTAL_UPDATE_URL": "https://mirror.example/releases",
		"FRACTAL_DOWNLOAD_MODELS": "false",
	}), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if got.AutoUpdate || got.UpdateURL != "https://mirror.example/releases" || got.DownloadModels {
		t.Errorf("got %+v", got)
	}
}

func TestParseWorkerGPUDevices(t *testing.T) {
	for devices, ok := range map[string]bool{
		"0": true, "0,1": true, "/dev/dri/renderD128": true, "amd:0": true, "amd:1, 0,/dev/dri/renderD129": true,
		"amd:": false, "amd:x": false, "amd:-1": false, "AMD:0": false, "amd": false, "gpu0": false,
	} {
		got, err := ParseWorker([]string{"--server", "http://host", "--token", "t", "--gpu-devices", devices},
			env(map[string]string{"HOME": "/home/u"}), io.Discard)
		if (err == nil) != ok || (ok && got.GPUDevices != devices) {
			t.Errorf("%q: %+v, %v", devices, got.GPUDevices, err)
		}
	}
}
