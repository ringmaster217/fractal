package subtitles

import (
	"encoding/xml"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"
)

// ttmlClock is what a TTML document says its times are counted in.
type ttmlClock struct {
	frameRate float64
	tickRate  float64
}

// read reads a time expression: a clock time, with frames or a fraction, or a
// number with a unit.
func (c ttmlClock) read(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if parts := strings.Split(s, ":"); len(parts) == 4 {
		// hh:mm:ss:ff
		whole, err := clock(strings.Join(parts[:3], ":"))
		frames, ferr := strconv.ParseFloat(parts[3], 64)
		if err != nil || ferr != nil || frames < 0 {
			return 0, errTime
		}
		return whole + time.Duration(frames/c.frameRate*float64(time.Second)), nil
	} else if len(parts) > 1 {
		return clock(s)
	}
	unit := strings.TrimLeft(s, "0123456789.")
	n, err := strconv.ParseFloat(strings.TrimSuffix(s, unit), 64)
	if err != nil || n < 0 || n > 1e12 {
		return 0, errTime
	}
	var each float64 // seconds
	switch unit {
	case "h":
		each = 3600
	case "m":
		each = 60
	case "s":
		each = 1
	case "ms":
		each = 0.001
	case "f":
		each = 1 / c.frameRate
	case "t":
		each = 1 / c.tickRate
	default:
		return 0, errTime
	}
	seconds := n * each
	if seconds > 1e6 {
		return 0, errTime
	}
	return time.Duration(seconds * float64(time.Second)), nil
}

func attr(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// parseTTML reads the paragraphs of a TTML document as cues. Styles and
// regions are lost.
func parseTTML(text string) ([]Cue, error) {
	d := xml.NewDecoder(strings.NewReader(text))
	// The text is UTF-8 by now, whatever its declaration says it was.
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	var (
		cues  []Cue
		cue   *Cue
		body  strings.Builder
		rates = ttmlClock{frameRate: 30, tickRate: 1}
		root  bool
	)
	for {
		token, err := d.Token()
		line, _ := d.InputPos()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, badLine(line, "the XML cannot be read")
		}
		switch t := token.(type) {
		case xml.StartElement:
			if !root {
				if t.Name.Local != "tt" {
					return nil, unsupported("is XML, but not TTML")
				}
				root = true
				if v, err := strconv.ParseFloat(attr(t, "frameRate"), 64); err == nil && v > 0 {
					rates.frameRate, rates.tickRate = v, v
				}
				if num, den, ok := strings.Cut(attr(t, "frameRateMultiplier"), " "); ok {
					n, nerr := strconv.ParseFloat(num, 64)
					m, merr := strconv.ParseFloat(den, 64)
					if nerr == nil && merr == nil && n > 0 && m > 0 {
						rates.frameRate *= n / m
					}
				}
				if v, err := strconv.ParseFloat(attr(t, "tickRate"), 64); err == nil && v > 0 {
					rates.tickRate = v
				}
				continue
			}
			switch t.Name.Local {
			case "p":
				if attr(t, "begin") == "" {
					continue
				}
				begin, err := rates.read(attr(t, "begin"))
				if err != nil {
					return nil, badLine(line, "%q is not a time", attr(t, "begin"))
				}
				var end time.Duration
				switch {
				case attr(t, "end") != "":
					end, err = rates.read(attr(t, "end"))
				case attr(t, "dur") != "":
					end, err = rates.read(attr(t, "dur"))
					end += begin
				default:
					return nil, badLine(line, "the paragraph says neither when it ends nor how long it lasts")
				}
				switch {
				case err != nil:
					return nil, badLine(line, "the paragraph's end cannot be read")
				case end < begin:
					return nil, badLine(line, "the cue ends before it starts")
				}
				cue = &Cue{Start: begin, End: end}
				body.Reset()
			case "br":
				if cue != nil {
					body.WriteString("\n")
				}
			}
		case xml.CharData:
			if cue != nil {
				// White space is formatting, as in HTML.
				words := strings.Join(strings.Fields(string(t)), " ")
				if words == "" {
					continue
				}
				if first := t[0]; (first == ' ' || first == '\n' || first == '\t') && body.Len() > 0 &&
					!strings.HasSuffix(body.String(), "\n") && !strings.HasSuffix(body.String(), " ") {
					body.WriteString(" ")
				}
				body.WriteString(strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(words))
				if last := t[len(t)-1]; last == ' ' || last == '\t' {
					body.WriteString(" ")
				}
			}
		case xml.EndElement:
			if t.Name.Local == "p" && cue != nil {
				if cue.Text = strings.TrimSpace(body.String()); cue.Text != "" {
					cues = append(cues, *cue)
				}
				cue = nil
			}
		}
	}
	if !root {
		return nil, unsupported("is XML, but not TTML")
	}
	return cues, nil
}
