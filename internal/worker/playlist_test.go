package worker

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// CI runs this on Windows too, which does not remove a file that is open.
func TestSegments(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, playlistName)
	playlist := "#EXTM3U\n#EXTINF:6.000000,\nseg-00001.m4s\n#EXTINF:1.500000,\nseg-00002.m4s\n#EXT-X-ENDLIST\n"
	if err := os.WriteFile(name, []byte(playlist), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := segments(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].AsDuration() != 6*time.Second || got[1].AsDuration() != 1500*time.Millisecond {
		t.Errorf("segments: %v", got)
	}
	if _, err := os.Stat(name); !os.IsNotExist(err) {
		t.Errorf("the playlist is still there: %v", err)
	}
}
