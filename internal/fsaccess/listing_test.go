//go:build unix

package fsaccess

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/protobuf/encoding/protojson"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

func TestBrowse(t *testing.T) {
	root := tempDir(t)
	mkdir(t, filepath.Join(root, "Zoo"), filepath.Join(root, "apple", "1"), filepath.Join(root, "apple", "2"),
		filepath.Join(root, "apple", ".3"), filepath.Join(root, ".hidden"))
	write(t, filepath.Join(root, "apple", "file"), "")
	link(t, "1", filepath.Join(root, "apple", "link-dir"))
	link(t, "file", filepath.Join(root, "apple", "link-file"))
	link(t, "/", filepath.Join(root, "apple", "link-out"))
	write(t, filepath.Join(root, "Banana.txt"), "sentinel-contents")
	write(t, filepath.Join(root, ".env"), "sentinel-contents")
	write(t, filepath.Join(root, "bad\xffname"), "")
	if err := syscall.Mkfifo(filepath.Join(root, "pipe"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := New(Options{Roots: []string{root}})
	ctx := t.Context()

	list := func(files, hidden bool) *fractalv1.BrowseFilesystemResponse {
		t.Helper()
		resp, next, err := f.Browse(ctx, BrowseQuery{Path: root, IncludeFiles: files, IncludeHidden: hidden, Size: 100})
		if err != nil || next != nil || resp.GetTotalSize() != int32(len(resp.Entries)) || resp.Path != root || resp.ParentPath != "" {
			t.Fatal(resp, next, err)
		}
		return resp
	}
	for _, tt := range []struct {
		files, hidden bool
		want          string
	}{
		{false, false, "apple Zoo"},
		{false, true, ".hidden apple Zoo"},
		{true, false, "apple Zoo Banana.txt pipe"},
		{true, true, ".hidden apple Zoo .env Banana.txt pipe"},
	} {
		if got := names(list(tt.files, tt.hidden).Entries); got != tt.want {
			t.Errorf("files %v hidden %v: %q, want %q", tt.files, tt.hidden, got, tt.want)
		}
	}

	resp := list(true, true)
	if e := entry(t, resp.Entries, "apple"); e.ChildDirectoryCount != 4 || e.Type != fractalv1.FilesystemEntry_DIRECTORY ||
		e.Path != filepath.Join(root, "apple") || !e.Readable || !e.Writable || e.Hidden || e.ModifyTime == nil || e.SizeBytes != 0 {
		t.Errorf("apple: %v", e)
	}
	if e := entry(t, list(true, false).Entries, "apple"); e.ChildDirectoryCount != 3 {
		t.Errorf("apple without hidden: %v", e)
	}
	if e := entry(t, resp.Entries, "Banana.txt"); e.Type != fractalv1.FilesystemEntry_FILE || e.SizeBytes != 17 || e.ChildDirectoryCount != -1 {
		t.Errorf("file: %v", e)
	}
	if e := entry(t, resp.Entries, "pipe"); e.Type != fractalv1.FilesystemEntry_OTHER || e.ChildDirectoryCount != -1 {
		t.Errorf("fifo: %v", e)
	}
	if !entry(t, resp.Entries, ".env").Hidden {
		t.Error(".env is not hidden")
	}

	// Contents are never returned.
	out, err := protojson.Marshal(resp)
	if err != nil || strings.Contains(string(out), "sentinel-contents") {
		t.Error(string(out), err)
	}

	for _, p := range []string{filepath.Join(root, "Banana.txt"), filepath.Join(root, "pipe")} {
		_, err := browse(ctx, f, p)
		wantCode(t, err, code.Code_INVALID_ARGUMENT)
	}
}

func TestBrowseCaps(t *testing.T) {
	root := tempDir(t)
	for _, d := range []string{"a", "b", "c"} {
		mkdir(t, filepath.Join(root, d, "1"), filepath.Join(root, d, "2"))
	}
	mkdir(t, filepath.Join(root, "d", "1"), filepath.Join(root, "d", "2"), filepath.Join(root, "d", "3"), filepath.Join(root, "d", "4"))
	f := New(Options{Roots: []string{root}})
	counts := func() (out []int32) {
		t.Helper()
		resp, err := browse(t.Context(), f, root)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range resp.Entries {
			out = append(out, e.ChildDirectoryCount)
		}
		return out
	}
	if got := counts(); !slices.Equal(got, []int32{2, 2, 2, 4}) {
		t.Error(got)
	}
	f.maxCounted = 3
	if got := counts(); !slices.Equal(got, []int32{2, 2, 2, -1}) {
		t.Error("per directory", got)
	}
	f.maxExamined = 4
	if got := counts(); !slices.Equal(got, []int32{2, 2, -1, -1}) {
		t.Error("per request", got)
	}
	f.maxEntries = 3
	_, err := browse(t.Context(), f, root)
	wantCode(t, err, code.Code_FAILED_PRECONDITION)
	_, err = f.Complete(t.Context(), root+"/", 0)
	wantCode(t, err, code.Code_FAILED_PRECONDITION)
}

// Links to directories sort with directories, whatever the page size.
func TestBrowseOrderWithLinks(t *testing.T) {
	root := tempDir(t)
	mkdir(t, filepath.Join(root, "Beta"), filepath.Join(root, "delta"))
	link(t, "Beta", filepath.Join(root, "alpha-link"))
	link(t, "delta", filepath.Join(root, "Echo-link"))
	write(t, filepath.Join(root, "aardvark"), "")
	write(t, filepath.Join(root, "Charlie"), "")
	link(t, "aardvark", filepath.Join(root, "bravo-link"))
	link(t, "absent", filepath.Join(root, "zz-dangling"))
	link(t, "/", filepath.Join(root, "yy-out"))
	f := New(Options{Roots: []string{root}})

	for _, tt := range []struct {
		files bool
		want  string
	}{
		{true, "alpha-link Beta delta Echo-link aardvark bravo-link Charlie yy-out zz-dangling"},
		{false, "alpha-link Beta delta Echo-link yy-out"},
	} {
		for _, size := range []int{1, 2, 100} {
			var got []string
			var after *Cursor
			for {
				resp, next, err := f.Browse(t.Context(), BrowseQuery{Path: root, IncludeFiles: tt.files, Size: size, After: after})
				if err != nil {
					t.Fatal(err)
				}
				if int(resp.GetTotalSize()) != len(strings.Fields(tt.want)) || len(resp.Entries) > size {
					t.Errorf("size %d: total %d, %d entries", size, resp.GetTotalSize(), len(resp.Entries))
				}
				for _, e := range resp.Entries {
					got = append(got, e.Name)
				}
				if next == nil {
					break
				}
				after = next
			}
			if strings.Join(got, " ") != tt.want {
				t.Errorf("files %v size %d: %q, want %q", tt.files, size, got, tt.want)
			}
		}
	}
}

func TestBadLinks(t *testing.T) {
	root := tempDir(t)
	mkdir(t, filepath.Join(root, "ok"), filepath.Join(root, "not\xffutf8"))
	link(t, "self", filepath.Join(root, "self"))
	link(t, strings.Repeat("n", 300), filepath.Join(root, "long-name"))
	link(t, strings.Repeat("ok/../", 600)+"absent", filepath.Join(root, "long-target"))
	link(t, "not\xffutf8", filepath.Join(root, "bad-bytes"))
	link(t, "\xfe", filepath.Join(root, "bad-absent"))
	bad := []string{"bad-absent", "bad-bytes", "long-name", "long-target", "self"}
	f := New(Options{Roots: []string{root}})

	resp, err := browse(t.Context(), f, root)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := names(resp.Entries), "ok "+strings.Join(bad, " "); got != want {
		t.Fatalf("%q, want %q", got, want)
	}
	c, err := f.Complete(t.Context(), root+"/", 0)
	if err != nil || names(c.Candidates) != "ok "+strings.Join(bad, " ") {
		t.Fatal(c, err)
	}
	for _, list := range [][]*fractalv1.FilesystemEntry{resp.Entries, c.Candidates} {
		for _, name := range bad {
			e := entry(t, list, name)
			if e.Type != fractalv1.FilesystemEntry_OTHER || !e.IsSymlink || e.Readable || e.ModifyTime == nil {
				t.Errorf("%s: %v", name, e)
			}
		}
	}
}

func TestUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores permission bits")
	}
	root := tempDir(t)
	locked := filepath.Join(root, "locked")
	mkdir(t, filepath.Join(locked, "inner"))
	link(t, "locked/inner", filepath.Join(root, "through"))
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	f := New(Options{Roots: []string{root}})
	ctx := t.Context()

	resp, err := browse(ctx, f, root)
	if err != nil {
		t.Fatal(err)
	}
	if e := entry(t, resp.Entries, "locked"); e.Readable || e.Writable || e.ChildDirectoryCount != -1 {
		t.Errorf("locked: %v", e)
	}
	if e := entry(t, resp.Entries, "through"); e.Readable || e.Type != fractalv1.FilesystemEntry_OTHER {
		t.Errorf("through: %v", e)
	}
	for _, p := range []string{locked, locked + "/inner", locked + "/absent"} {
		_, err := browse(ctx, f, p)
		wantCode(t, err, code.Code_FAILED_PRECONDITION)
	}
	c, err := f.Complete(ctx, locked+"/", 0)
	if err != nil || len(c.Candidates) != 0 {
		t.Error(c, err)
	}
	for _, p := range []string{locked, locked + "/inner"} {
		v, err := f.Validate(ctx, p, storagePurpose)
		if err != nil || v.Readable || v.Issues[0].Code != IssueNotReadable {
			t.Error(p, v, err)
		}
	}
}

func TestComplete(t *testing.T) {
	root := tempDir(t)
	mkdir(t, filepath.Join(root, "movies"), filepath.Join(root, "Music"), filepath.Join(root, ".cache"),
		filepath.Join(root, "solo"), filepath.Join(root, "ét"), filepath.Join(root, "ès"))
	write(t, filepath.Join(root, "movie-list.txt"), "")
	f := New(Options{Roots: []string{root}})
	complete := func(typed string, limit int) (string, string) {
		t.Helper()
		c, err := f.Complete(t.Context(), root+"/"+typed, limit)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range c.Candidates {
			if e.Path != root+"/"+typed[:strings.LastIndex(typed, "/")+1]+e.Name || e.ChildDirectoryCount != -1 {
				t.Errorf("%q: candidate %v", typed, e)
			}
		}
		return names(c.Candidates), strings.TrimPrefix(c.CommonPrefix, root+"/")
	}
	for _, tt := range []struct {
		typed, names, common string
		limit                int
	}{
		{"mov", "movies movie-list.txt", "movie", 0},
		// The common prefix is over every match, not those returned.
		{"mov", "movies", "movie", 1},
		{"m", "movies movie-list.txt", "movie", 0},
		{"Mu", "Music", "Music/", 0},
		{"movie-", "movie-list.txt", "movie-list.txt", 0},
		{"so", "solo", "solo/", 0},
		{".", ".cache", ".cache/", 0},
		{"..", "", "..", 0},
		{"nothing", "", "nothing", 0},
		{"", "movies Music solo ès ét movie-list.txt", "", 0},
		// The two names share a byte of their first letter, not the letter.
		{"\u00e9", "ét", "ét/", 0},
		{"solo/", "", "solo/", 0},
		{"absent/x", "", "absent/x", 0},
		{"movie-list.txt/", "", "movie-list.txt/", 0},
		// A prefix through "..", as typed.
		{"solo/../so", "solo", "solo/../solo/", 0},
	} {
		got, common := complete(tt.typed, tt.limit)
		if got != tt.names || common != tt.common {
			t.Errorf("%q: %q, %q; want %q, %q", tt.typed, got, common, tt.names, tt.common)
		}
	}
	if got := commonPrefix([]item{{name: "ès"}, {name: "ét"}}); got != "" {
		t.Errorf("%q", got)
	}
}

func TestCompleteLimit(t *testing.T) {
	root := tempDir(t)
	for i := range 120 {
		mkdir(t, filepath.Join(root, fmt.Sprintf("d%03d", i)))
	}
	f := New(Options{Roots: []string{root}})
	for limit, want := range map[int]int{0: 20, 5: 5, 100: 100, 1000: 100} {
		c, err := f.Complete(t.Context(), root+"/", limit)
		if err != nil || len(c.Candidates) != want || c.CommonPrefix != root+"/d" {
			t.Errorf("limit %d: %d candidates, %q, %v", limit, len(c.GetCandidates()), c.GetCommonPrefix(), err)
		}
	}
}
