package subtitles

// What a subtitle file beside a video says about itself in its name, such as
// "Arrival (2016).en.sdh.srt".

import (
	"path/filepath"
	"strings"

	"golang.org/x/text/language"
	"golang.org/x/text/language/display"

	"github.com/ringmaster217/fractal/internal/media"
)

// undetermined is the language of a track that does not say.
const undetermined = "und"

type sidecarName struct {
	language                        string
	forced, hearingImpaired, preset bool // preset is "default"
}

// languageNames are what people write in file names besides codes.
var languageNames = func() map[string]string {
	out := map[string]string{}
	for _, code := range []string{
		"ar", "bg", "cs", "da", "de", "el", "en", "es", "et", "fa", "fi", "fr", "he", "hi", "hr", "hu", "id", "is", "it", "ja",
		"ko", "lt", "lv", "ms", "nl", "no", "pl", "pt", "ro", "ru", "sk", "sl", "sr", "sv", "th", "tr", "uk", "vi", "zh",
	} {
		tag := language.MustParse(code)
		out[strings.ToLower(display.English.Languages().Name(tag))] = code
		out[strings.ToLower(display.Self.Name(tag))] = code
	}
	return out
}()

// matchSidecar reports whether a file is the subtitles of a video, and how
// much of the video's name it repeats: of several videos, the one it repeats
// most of is meant.
func matchSidecar(video, file string) (sidecarName, int, bool) {
	stem := strings.TrimSuffix(video, filepath.Ext(video))
	rest := strings.TrimSuffix(file, filepath.Ext(file))
	if len(rest) < len(stem) || !strings.EqualFold(rest[:len(stem)], stem) {
		return sidecarName{}, 0, false
	}
	rest = rest[len(stem):]
	if rest != "" && !strings.ContainsRune(".-_ ", rune(rest[0])) {
		return sidecarName{}, 0, false
	}
	out := sidecarName{language: undetermined}
	hi := false
	for _, word := range strings.FieldsFunc(rest, func(r rune) bool { return strings.ContainsRune(".[]() _", r) }) {
		switch lower := strings.ToLower(word); lower {
		case "forced", "foreign":
			out.forced = true
		case "sdh", "cc":
			out.hearingImpaired = true
		case "default":
			out.preset = true
		case "hi":
			// Hindi, unless the language is given besides.
			hi = true
		default:
			if code, ok := languageNames[lower]; ok {
				out.language = code
			} else if len(word) == 2 || len(word) == 3 || strings.ContainsRune(word, '-') {
				if code := media.Language(word); code != "" {
					out.language = code
				}
			}
		}
	}
	if hi {
		if out.language == undetermined {
			out.language = "hi"
		} else {
			out.hearingImpaired = true
		}
	}
	return out, len(stem), true
}

// label is what a track is called when nothing better is given.
func label(lang string, forced, hearingImpaired bool) string {
	name := "Unknown language"
	if tag, err := language.Parse(lang); err == nil && lang != undetermined {
		if n := display.English.Tags().Name(tag); n != "" {
			name = n
		}
	}
	switch {
	case forced:
		name += " (Forced)"
	case hearingImpaired:
		name += " (SDH)"
	}
	return name
}
