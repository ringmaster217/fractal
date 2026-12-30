// Package subtitles is the servable subtitle tracks of items (spec sections 6.1
// and 6.2): reading the text formats, keeping the files as they came, writing
// them out as WebVTT or SRT with their timing applied, and finding them inside
// and beside the media files. It writes the subtitle_tracks table; catalog
// reads it.
package subtitles

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// Cue is a line of text and when it shows. Text is WebVTT cue text: lines
// joined with "\n", with <i>, <b> and <u> for emphasis.
type Cue struct {
	Start, End time.Duration
	Text       string
	// Settings are WebVTT cue settings, such as "line:0".
	Settings string
}

// File is a subtitle file that has been read.
type File struct {
	Format   fractalv1.SubtitleTrack_Format
	Encoding string
	Cues     []Cue
}

// ParseError says what is wrong with a file.
type ParseError struct {
	// Line is the first that is wrong, counting from 1; 0 for the whole file.
	Line   int
	Reason string
	// Unsupported says the file is of no format that is kept, such as
	// image-based subtitles.
	Unsupported bool
}

func (e *ParseError) Error() string {
	if e.Line > 0 {
		return "line " + strconv.Itoa(e.Line) + ": " + e.Reason
	}
	return e.Reason
}

func badLine(line int, format string, args ...any) *ParseError {
	return &ParseError{Line: line, Reason: fmt.Sprintf(format, args...)}
}

func unsupported(reason string) *ParseError {
	return &ParseError{Reason: reason, Unsupported: true}
}

var errNotText = unsupported("is not a text subtitle file")

// maxCues is more than any film has; a file with more is not a subtitle.
const maxCues = 100_000

// Parse reads a subtitle file. lang is its BCP-47 tag if known, which helps to
// tell its encoding. The error is a *ParseError.
func Parse(data []byte, lang string) (*File, error) {
	// The two kinds of picture subtitles.
	switch {
	case len(data) > 2 && data[0] == 'P' && data[1] == 'G' && data[2] < 9:
		return nil, unsupported("PGS subtitles are pictures, not text")
	case len(data) > 4 && string(data[:4]) == "\x00\x00\x01\xba":
		return nil, unsupported("VobSub subtitles are pictures, not text")
	}
	text, encoding, err := decode(data, lang)
	if err != nil {
		return nil, err
	}
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(text, "\n")
	out := &File{Encoding: encoding}

	head := ""
	for _, line := range lines {
		if head = strings.TrimSpace(line); head != "" {
			break
		}
	}
	lower := strings.ToLower(head)
	switch {
	case head == "":
		return nil, unsupported("the file is empty")
	case strings.HasPrefix(head, "WEBVTT"):
		out.Format = fractalv1.SubtitleTrack_WEBVTT
		out.Cues, err = parseVTT(lines)
	case lower == "[script info]" || lower == "[events]" || lower == "[v4+ styles]" || lower == "[v4 styles]":
		out.Cues, out.Format, err = parseASS(lines)
	case strings.HasPrefix(head, "<?xml") || strings.HasPrefix(head, "<tt") || strings.HasPrefix(head, "<!--"):
		out.Format = fractalv1.SubtitleTrack_TTML
		out.Cues, err = parseTTML(text)
	case strings.HasPrefix(head, "# VobSub index file"):
		return nil, unsupported("VobSub subtitles are pictures, not text")
	case strings.Contains(text, "-->"):
		out.Format = fractalv1.SubtitleTrack_SRT
		out.Cues, err = parseSRT(lines)
	default:
		return nil, unsupported("is not SRT, WebVTT, ASS, SSA or TTML")
	}
	if err != nil {
		return nil, err
	}
	switch {
	case len(out.Cues) == 0:
		return nil, &ParseError{Reason: "has no cues"}
	case len(out.Cues) > maxCues:
		return nil, &ParseError{Reason: "has too many cues"}
	}
	slices.SortStableFunc(out.Cues, func(a, b Cue) int { return cmp.Compare(a.Start, b.Start) })
	return out, nil
}

var errTime = errors.New("not a time")

// clock reads "1:02:03.450", "02:03,450" and the like: hours may be left out,
// and the fraction is of a second.
func clock(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	whole, fraction, _ := strings.Cut(strings.Replace(s, ",", ".", 1), ".")
	parts := strings.Split(whole, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, errTime
	}
	var total time.Duration
	for i, p := range parts {
		n, err := digits(p)
		// Only the first part may run over.
		if err != nil || (i > 0 && n >= 60) || n > 100_000 {
			return 0, errTime
		}
		total = total*60 + time.Duration(n)
	}
	total *= time.Second
	if fraction != "" {
		n, err := digits(fraction)
		if err != nil || len(fraction) > 9 {
			return 0, errTime
		}
		scale := time.Second
		for range fraction {
			scale /= 10
		}
		total += time.Duration(n) * scale
	}
	return total, nil
}

func digits(s string) (int, error) {
	if s == "" || strings.Trim(s, "0123456789") != "" || len(s) > 9 {
		return 0, errTime
	}
	return strconv.Atoi(s)
}

// timing reads "start --> end" and what follows on the line.
func timing(line string, number int) (Cue, error) {
	from, to, ok := strings.Cut(line, "-->")
	if !ok {
		return Cue{}, badLine(number, "expected a time range such as 00:00:01,000 --> 00:00:04,000")
	}
	rest := strings.Fields(to)
	start, err1 := clock(from)
	var end time.Duration
	err2 := errTime
	if len(rest) > 0 {
		end, err2 = clock(rest[0])
	}
	switch {
	case err1 != nil || err2 != nil:
		return Cue{}, badLine(number, "%q is not a time range", strings.TrimSpace(line))
	case end < start:
		return Cue{}, badLine(number, "the cue ends before it starts")
	}
	return Cue{Start: start, End: end, Settings: strings.Join(rest[1:], " ")}, nil
}
