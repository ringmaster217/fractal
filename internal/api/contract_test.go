package api_test

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// The spec, relative to this package.
const specPath = "../../docs/media-server-api-design.md"

// of returns a constructor for an empty T.
func of[T any, P interface {
	*T
	proto.Message
}]() func() proto.Message {
	return func() proto.Message { return P(new(T)) }
}

// examples gives, per spec heading, the message type of each JSON example under
// it, in document order. A top-level array decodes element by element.
var examples = map[string][]func() proto.Message{
	"### 2.15 Long-running operations (AIP-151)": {of[fractalv1.Operation]()},
	"### 2.16 Errors (AIP-193)":                  {of[fractalv1.ErrorResponse]()},
	"### 3.4 Authentication methods": {
		of[fractalv1.SignInRequest](), of[fractalv1.SignInResponse](),
	},
	"### 4.6 Search": {of[fractalv1.SearchResponse]()},
	"### 5.3 Methods": {
		of[fractalv1.BatchMarkPlayedRequest](), of[fractalv1.BatchMarkPlayedRequest](),
		of[fractalv1.BatchMarkPlayedRequest](), of[fractalv1.BatchMarkPlayedRequest](),
		of[fractalv1.WatchState](), of[fractalv1.WatchState](),
	},
	"### 5.4 Embedded user state": {of[fractalv1.Episode]()},
	"### 5.5 Continue watching":   {of[fractalv1.ListContinueWatchingResponse]()},
	"#### 5.6.1 Methods": {
		of[fractalv1.CreatePlaybackSessionRequest](), of[fractalv1.CreatePlaybackSessionResponse](),
	},
	"#### 5.6.2 How state is maintained":  {of[fractalv1.PlaybackSession]()},
	"#### 5.6.3 Concurrent stream limits": {of[fractalv1.ErrorResponse]()},
	"### 6.2 Subtitle methods": {
		of[fractalv1.UploadSubtitleTrackRequest](), of[fractalv1.SubtitleTrack](),
	},
	"### 6.4 Automatic alignment": {of[fractalv1.AutoAlignSubtitleTrackRequest]()},
	"### 6.5 Generating subtitles from a transcript": {
		of[fractalv1.GenerateSubtitlesFromTranscriptRequest](),
	},
	"### 6.8 Trickplay":                   {of[fractalv1.TrickplayIndex]()},
	"### 7.5 Hardware acceleration":       {of[fractalv1.TranscodeCapabilities]()},
	"### 7.10 Backup, export, and import": {of[fractalv1.Import]()},
	"### 7.11 Health and readiness":       {of[fractalv1.Readiness]()},
	"### 7.12 Software updates":           {of[fractalv1.SoftwareUpdate]()},
	"### 8.5 Queueing": {
		of[fractalv1.CreateTranscodeJobRequest](), of[fractalv1.TranscodeJob](),
		of[fractalv1.CreateTranscodeJobRequest](),
	},
	"### 9.5 Worker-plane methods": {
		of[fractalv1.RegisterWorkerRequest](), of[fractalv1.RegisterWorkerResponse](),
		of[fractalv1.LeaseTaskRequest](), of[fractalv1.LeaseTaskResponse](),
		of[fractalv1.ExtendLeaseRequest](),
	},
	"### 11.2 Connecting":   {of[fractalv1.CreateEventTicketResponse]()},
	"### 11.3 Frame format": {of[fractalv1.Event]()},
	"## 13. End-to-end walkthrough": {
		of[fractalv1.ServerInfo](), of[fractalv1.Settings](),
		of[fractalv1.TranscodeTvShowRequest](), of[fractalv1.TranscodeFanOutResponse](),
		of[fractalv1.TranscodeItemRequest](), of[fractalv1.TranscodeJob](), of[fractalv1.TranscodeJob](),
		of[fractalv1.Transcript](),
		of[fractalv1.AutoAlignSubtitleTrackRequest](), of[fractalv1.AutoAlignSubtitleTrackRequest](),
		of[fractalv1.SubtitleTrack](),
		of[fractalv1.Marker](), of[fractalv1.Marker](), of[fractalv1.TrickplayInfo](),
		of[fractalv1.WatchState](), of[fractalv1.PlaybackSession](),
		of[fractalv1.TerminatePlaybackSessionRequest](),
		of[fractalv1.Export](), of[fractalv1.Import](), of[fractalv1.ImportMetadata](), of[fractalv1.Import](),
	},
}

// The spec elides some values with "…". That is a valid string, but not a valid
// enum or timestamp, so those two are filled in.
var placeholders = []struct{ old, new string }{
	{`"permissions": ["…"]`, `"permissions": ["SERVER_MANAGE"]`},
	{`"expireTime": "…"`, `"expireTime": "2026-08-04T17:32:00Z"`},
}

// specExamples returns every JSON value in a non-proto code block, by heading.
// Braces that do not start valid JSON ("/v1/movies/{movie}") are skipped; a
// broken example therefore shows up as a wrong count.
func specExamples(t *testing.T) map[string][]string {
	t.Helper()
	data, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, p := range placeholders {
		if !strings.Contains(text, p.old) {
			t.Fatalf("placeholder %s is no longer in the spec; remove it from the test", p.old)
		}
		text = strings.ReplaceAll(text, p.old, p.new)
	}

	out := map[string][]string{}
	var heading, lang string
	var block strings.Builder
	inBlock := false
	for _, line := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(line, "```") && !inBlock:
			inBlock, lang = true, line[3:]
			block.Reset()
		case strings.HasPrefix(line, "```"):
			inBlock = false
			if lang != "proto" {
				out[heading] = append(out[heading], jsonValues(block.String())...)
			}
		case inBlock:
			block.WriteString(line + "\n")
		case strings.HasPrefix(line, "#"):
			heading = line
		}
	}
	for h, v := range out {
		if len(v) == 0 {
			delete(out, h)
		}
	}
	return out
}

func jsonValues(s string) []string {
	var out []string
	for i := 0; i < len(s); i++ {
		if s[i] != '{' && s[i] != '[' {
			continue
		}
		d := json.NewDecoder(strings.NewReader(s[i:]))
		var raw json.RawMessage
		if d.Decode(&raw) == nil {
			out = append(out, string(raw))
			i += int(d.InputOffset()) - 1
		}
	}
	return out
}

func TestSpecExamplesRoundTrip(t *testing.T) {
	found := specExamples(t)
	for heading := range examples {
		if len(found[heading]) == 0 {
			t.Errorf("no examples found under %q", heading)
		}
	}
	for heading, values := range found {
		types := examples[heading]
		if len(values) != len(types) {
			t.Errorf("%q: %d examples in the spec, %d types in the table:\n%s",
				heading, len(values), len(types), strings.Join(values, "\n"))
			continue
		}
		for i, value := range values {
			t.Run(fmt.Sprintf("%s/%d", heading, i), func(t *testing.T) {
				if !strings.HasPrefix(value, "[") {
					roundTrip(t, value, types[i])
					return
				}
				var elements []json.RawMessage
				if err := json.Unmarshal([]byte(value), &elements); err != nil {
					t.Fatal(err)
				}
				for _, e := range elements {
					roundTrip(t, string(e), types[i])
				}
			})
		}
	}
}

// Event.payload is a free-form object; check the documented one against its type.
func TestSpecEventPayload(t *testing.T) {
	frames := specExamples(t)["### 11.3 Frame format"]
	if len(frames) != 1 {
		t.Fatalf("want one frame example, got %d", len(frames))
	}
	var frame struct{ Payload json.RawMessage }
	if err := json.Unmarshal([]byte(frames[0]), &frame); err != nil {
		t.Fatal(err)
	}
	roundTrip(t, string(frame.Payload), of[fractalv1.TaskProgressPayload]())
}

// roundTrip decodes in (unknown fields and enum names are errors), encodes it
// again and checks that nothing in the original was lost or changed.
func roundTrip(t *testing.T, in string, newMessage func() proto.Message) {
	t.Helper()
	msg := newMessage()
	if err := protojson.Unmarshal([]byte(in), msg); err != nil {
		t.Fatalf("decoding into %T: %v\n%s", msg, err, in)
	}
	out, err := protojson.MarshalOptions{EmitDefaultValues: true}.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	var want, got any
	if err := json.Unmarshal([]byte(in), &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if diffs := missing("$", want, got); len(diffs) > 0 {
		t.Errorf("%T lost or changed:\n%s\nencoded: %s", msg, strings.Join(diffs, "\n"), out)
	}
	again := newMessage()
	if err := protojson.Unmarshal(out, again); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(msg, again) {
		t.Errorf("%T differs after a second decode", msg)
	}
}

// missing lists everything in want that got does not hold. got may have more
// (default values). Durations compare by value: protojson writes "93.5s" as "93.500s".
func missing(path string, want, got any) []string {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return []string{fmt.Sprintf("%s: want an object, got %v", path, got)}
		}
		var diffs []string
		for k, v := range w {
			if _, ok := g[k]; !ok {
				diffs = append(diffs, path+"."+k+": missing")
				continue
			}
			diffs = append(diffs, missing(path+"."+k, v, g[k])...)
		}
		slices.Sort(diffs)
		return diffs
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			return []string{fmt.Sprintf("%s: want %v, got %v", path, want, got)}
		}
		var diffs []string
		for i := range w {
			diffs = append(diffs, missing(fmt.Sprintf("%s[%d]", path, i), w[i], g[i])...)
		}
		return diffs
	case string:
		if g, ok := got.(string); ok && sameDuration(w, g) {
			return nil
		}
	}
	if !reflect.DeepEqual(want, got) {
		return []string{fmt.Sprintf("%s: want %#v, got %#v", path, want, got)}
	}
	return nil
}

func sameDuration(a, b string) bool {
	if !strings.HasSuffix(a, "s") || !strings.HasSuffix(b, "s") {
		return false
	}
	x, errX := time.ParseDuration(a)
	y, errY := time.ParseDuration(b)
	return errX == nil && errY == nil && x == y
}

func TestMissingDetectsLoss(t *testing.T) {
	for name, c := range map[string]struct {
		want, got any
		diffs     int
	}{
		"dropped key":      {map[string]any{"a": 1.0, "b": 2.0}, map[string]any{"a": 1.0}, 1},
		"number to string": {map[string]any{"a": 1.0}, map[string]any{"a": "1"}, 1},
		"shorter list":     {[]any{1.0, 2.0}, []any{1.0}, 1},
		"extra default":    {map[string]any{"a": 1.0}, map[string]any{"a": 1.0, "b": ""}, 0},
		"same duration":    {"93.5s", "93.500s", 0},
		"other duration":   {"93.5s", "93s", 1},
	} {
		if diffs := missing("$", c.want, c.got); len(diffs) != c.diffs {
			t.Errorf("%s: got %v", name, diffs)
		}
	}
}
