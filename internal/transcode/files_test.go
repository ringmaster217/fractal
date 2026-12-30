package transcode

import (
	"os"
	"path/filepath"
	"testing"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

func TestReplace(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "m_1", "720p")
	put := func(dir, file string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, file), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put(target, "old")
	staged := filepath.Join(root, stagingDir, "t_1", "l_1")
	put(staged, "new")
	if err := replace(root, staged, target); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(target)
	if err != nil || len(entries) != 1 || entries[0].Name() != "new" {
		t.Errorf("placed: %v %v", entries, err)
	}
	if left, err := filepath.Glob(filepath.Join(root, stagingDir, "old-*")); err != nil || len(left) != 0 {
		t.Errorf("left: %v %v", left, err)
	}
}

func TestCompleteOutput(t *testing.T) {
	for name, c := range map[string]struct {
		files []string
		ok    bool
	}{
		"single":        {[]string{"media.mp4"}, true},
		"segments":      {[]string{"init.mp4", "seg-00001.m4s", "seg-00002.m4s"}, true},
		"mixed":         {[]string{"media.mp4", "init.mp4"}, false},
		"only init":     {[]string{"init.mp4"}, false},
		"no init":       {[]string{"seg-00001.m4s"}, false},
		"a gap":         {[]string{"init.mp4", "seg-00001.m4s", "seg-00003.m4s"}, false},
		"nothing there": {nil, false},
	} {
		files := map[string]int64{}
		for _, f := range c.files {
			files[f] = 1
		}
		if err := complete(fractalv1.TranscodeTask_RENDITION, files); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
