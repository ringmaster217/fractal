// Package filtertest holds what tests of filter schemas share.
//
// The schemas that package filter tests the spec's examples with are stand-ins.
// Tasks 13, 16, 17, 22, 24 and 35 of plan.md each build a list method the
// examples filter: they must compile SpecExamples(t, "<resource>") against
// their real schema.
package filtertest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// Example is a filter written in the API design document.
type Example struct{ Resource, Filter string }

// resources says what each example filters. A new example in the spec has to be
// added here, and then has to compile.
var resources = map[string]string{
	`releaseDate >= "2020-01-01" AND genres:"Science Fiction"`:   "movies",
	`userState.played = false`:                                   "movies",
	`cast.personId = "p_3k9a1x"`:                                 "movies",
	`title:"cranston"`:                                           "movies",
	`releaseDate >= "2010-01-01"`:                                "search",
	`episode.airDate < "2020-01-01"`:                             "batchMarkPlayed",
	`state = RUNNING OR state = QUEUED`:                          "transcodeJobs",
	`batchId = "…"`:                                              "transcodeJobs",
	`pinnedWorkerId = "w_gpu01"`:                                 "transcodeJobs",
	`type = TRANSCRIPTION AND state = FAILED`:                    "transcodeTasks",
	`state = RUNNING`:                                            "transcodeTasks",
	`state = IDLE AND capabilities.accelerators.backend = NVENC`: "workers",
	`state = PLAYING OR state = PAUSED OR state = STARTING`:      "playbackSessions",
	`userId = "u_k91xa2"`:                                        "playbackSessions",
	`movieId = "m_7f3kq9"`:                                       "playbackSessions",
}

var (
	inFence = regexp.MustCompile(`[?&]filter=(.+?)\s*$`)
	span    = regexp.MustCompile("`([^`]+)`")
	inSpan  = regexp.MustCompile(`(?:^|[?& ])filter=(.+)$`)
	inJSON  = regexp.MustCompile(`"filter":\s*("(?:[^"\\]|\\.)*")`)
)

// extract finds the filters in the document: in request lines of code blocks,
// in inline code, and in JSON bodies.
func extract(t testing.TB, doc string) []string {
	var out []string
	fenced := false
	for _, line := range strings.Split(doc, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
			continue
		}
		var found []string
		if fenced {
			if m := inFence.FindStringSubmatch(line); m != nil {
				found = append(found, m[1])
			}
			if m := inJSON.FindStringSubmatch(line); m != nil {
				var s string
				if err := json.Unmarshal([]byte(m[1]), &s); err != nil {
					t.Fatalf("filter in %q: %v", line, err)
				}
				found = append(found, s)
			}
		} else {
			for _, s := range span.FindAllStringSubmatch(line, -1) {
				if m := inSpan.FindStringSubmatch(s[1]); m != nil {
					found = append(found, m[1])
				}
			}
		}
		out = append(out, found...)
	}
	return out
}

// SpecExamples returns the filter examples of the design document for the
// named resource, or all of them if resource is "".
func SpecExamples(t testing.TB, resource string) []Example {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	doc, err := os.ReadFile(filepath.Join(filepath.Dir(file), "../../../docs/media-server-api-design.md"))
	if err != nil {
		t.Fatal(err)
	}
	found := extract(t, string(doc))
	var out []Example
	for _, f := range found {
		r, ok := resources[f]
		if !ok {
			t.Errorf("unclassified filter example in the spec: %s", f)
		}
		if resource == "" || r == resource {
			out = append(out, Example{r, f})
		}
	}
	for f := range resources {
		if !slices.Contains(found, f) {
			t.Errorf("filter example no longer in the spec: %s", f)
		}
	}
	return out
}
