package catalog

// Names: what a file's path says about the movie or episode in it.

import (
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// MovieName is what the path of a movie file says.
type MovieName struct {
	Title  string
	Year   int
	TmdbID int64  // from a "{tmdb-123}" hint
	ImdbID string // from a "{imdb-tt0123}" hint
}

// EpisodeName is what the path of an episode file says.
type EpisodeName struct {
	Show       string
	ShowYear   int
	Season     int // 0 = specials
	Episode    int
	EndEpisode int // the last of a multi-episode file; 0 otherwise
	Title      string
}

var (
	tmdbHint = regexp.MustCompile(`(?i)[\[{(]\s*tmdb(?:id)?\s*[-=:]\s*(\d{1,12})\s*[\]})]`)
	imdbHint = regexp.MustCompile(`(?i)[\[{(]\s*(?:imdb(?:id)?\s*[-=:]\s*)?(tt\d{6,10})\s*[\]})]`)
	brackets = regexp.MustCompile(`\[[^\]]*\]|\{[^}]*\}`)
	parenned = regexp.MustCompile(`\((1[89]\d\d|20\d\d)\)`)
	// Words that only a release name holds. Words that a title may hold, such
	// as "web" or "extended", are not among them.
	releaseTag = regexp.MustCompile(`(?i)^(480p|576p|720p|1080[pi]|2160p|4320p|4k|uhd|blu-?ray|bdrip|brrip|webrip|web-?dl|hdtv|pdtv|dvdrip|dvdscr|remux|x26[45]|h26[45]|h\.26[45]|hevc|xvid|divx|aac(2\.0|5\.1)?|ac3|eac3|dts(-hd)?|truehd|ddp?5\.1|10bit|hdr10(\+)?)(-[a-z0-9]+)?$`)
)

// words splits a name into its words. Dots and underscores separate words in
// names that have no spaces of their own.
func words(name string) []string {
	if strings.Count(name, " ") < strings.Count(name, ".")+strings.Count(name, "_") {
		name = strings.ReplaceAll(name, ".", " ")
	}
	return strings.Fields(strings.ReplaceAll(name, "_", " "))
}

func plausibleYear(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil || len(s) != 4 || n < 1888 || n > time.Now().Year()+2 {
		return 0
	}
	return n
}

// clean trims the punctuation that release names leave around a title.
func clean(title string) string {
	title = strings.Join(strings.Fields(title), " ")
	title = strings.TrimRight(title, " -–([{,:")
	title = strings.TrimLeft(title, " -–)]},:.")
	return title
}

func untilTag(w []string) []string {
	for i, word := range w {
		if releaseTag.MatchString(strings.Trim(word, "()")) {
			return w[:i]
		}
	}
	return w
}

// titleYear reads a name such as "Arrival (2016)" or
// "Arrival.2016.1080p.BluRay".
func titleYear(name string) (string, int) {
	stripped := brackets.ReplaceAllString(name, " ")
	if clean(parenned.ReplaceAllString(stripped, " ")) == "" {
		stripped = strings.NewReplacer("[", " ", "]", " ", "{", " ", "}", " ").Replace(name)
	}
	w := words(stripped)
	joined := strings.Join(w, " ")

	// A year in parentheses says where the title ends.
	if all := parenned.FindAllStringSubmatchIndex(joined, -1); len(all) > 0 {
		last := all[len(all)-1]
		year := plausibleYear(joined[last[2]:last[3]])
		if title := clean(joined[:last[0]]); title != "" && year != 0 {
			return title, year
		}
	}
	// Otherwise the last bare year before the release tags, which is not the
	// first word: "2001 A Space Odyssey" and "1917" are titles.
	w = strings.Fields(joined)
	before := untilTag(w)
	for i := len(before) - 1; i > 0; i-- {
		if year := plausibleYear(strings.Trim(before[i], "()")); year != 0 {
			if title := clean(strings.Join(before[:i], " ")); title != "" {
				return title, year
			}
		}
	}
	title := clean(strings.Join(before, " "))
	if title == "" {
		title = clean(joined)
	}
	if title == "" {
		title = name
	}
	return title, 0
}

// genericName reports names that say nothing about the film in them.
func genericName(title string) bool {
	switch strings.ToLower(title) {
	case "movie", "video", "film", "index", "main", "title", "feature":
		return true
	}
	return false
}

// ParseMovie reads the path of a movie file, relative to its library
// directory and written with "/".
func ParseMovie(rel string) MovieName {
	file := path.Base(rel)
	name := strings.TrimSuffix(file, path.Ext(file))
	folder := ""
	if dir := path.Dir(rel); dir != "." {
		folder = path.Base(dir)
	}

	var out MovieName
	for _, s := range []*string{&name, &folder} {
		if m := tmdbHint.FindStringSubmatch(*s); m != nil {
			if out.TmdbID == 0 {
				out.TmdbID, _ = strconv.ParseInt(m[1], 10, 64)
			}
			*s = tmdbHint.ReplaceAllString(*s, " ")
		}
		if m := imdbHint.FindStringSubmatch(*s); m != nil {
			if out.ImdbID == "" {
				out.ImdbID = strings.ToLower(m[1])
			}
			*s = imdbHint.ReplaceAllString(*s, " ")
		}
	}
	out.Title, out.Year = titleYear(name)
	if folder != "" {
		title, year := titleYear(folder)
		if (out.Year == 0 && year != 0) || genericName(out.Title) {
			out.Title, out.Year = title, year
		}
	}
	return out
}

var (
	// S01E05, s1.e5; further episodes are read by moreEpisodes.
	sxxexx = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])s(\d{1,2})[ ._-]?e(\d{1,3})`)
	// 1x05. A preceding letter or digit excludes resolutions such as 1920x1080.
	nxnn   = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(\d{1,2})x(\d{2,3})`)
	spoken = regexp.MustCompile(`(?i)season[ ._-]*(\d{1,2})[ ._-]*episode[ ._-]*(\d{1,3})`)

	// Numbers that mean an episode only inside a season folder.
	leading  = regexp.MustCompile(`^(\d{1,3})(?:$|[ ._]*[-–][ ._]*|[._ ]+)`)
	labelled = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:episode|ep|e)[ ._-]?(\d{1,3})`)
	dashed   = regexp.MustCompile(` [-–] (\d{1,3})`)

	nextSeasonEpisode = regexp.MustCompile(`(?i)^[ ._-]?e(\d{1,3})`)
	nextRange         = regexp.MustCompile(`(?i)^-(\d{1,3})`)
	nextX             = regexp.MustCompile(`(?i)^[-x](\d{2,3})`)

	seasonFolder = regexp.MustCompile(`(?i)^(?:(?:season|series)[ ._-]*(\d{1,4})|s(\d{1,2}))(?:[ ._]*\(\d{4}\))?(?:[ ._]*[-–].*)?$`)
	seasonMarks  = regexp.MustCompile(`(?i)(?:^|[ ._-]+)(?:s\d{1,2}|(?:season|series)[ ._-]*\d{1,2}|complete)(?:$|[ ._-]+)`)
)

// seasonOfFolder is the season a folder name stands for.
func seasonOfFolder(name string) (int, bool) {
	if strings.EqualFold(name, "specials") {
		return 0, true
	}
	m := seasonFolder.FindStringSubmatch(name)
	if m == nil {
		return 0, false
	}
	n, _ := strconv.Atoi(m[1] + m[2])
	return n, true
}

// boundary reports whether a number ends at i.
func boundary(s string, i int) bool {
	if i >= len(s) {
		return true
	}
	r := rune(s[i])
	return !unicode.IsLetter(r) && !unicode.IsDigit(r)
}

// moreEpisodes reads "E06", "-E07" or "-08" after an episode marker, returning
// the last episode named and where the marker ends.
func moreEpisodes(s string, end int, first int, patterns ...*regexp.Regexp) (last, newEnd int) {
	last, newEnd = 0, end
	for {
		found := false
		for _, re := range patterns {
			m := re.FindStringSubmatchIndex(s[newEnd:])
			if m == nil {
				continue
			}
			n, _ := strconv.Atoi(s[newEnd+m[2] : newEnd+m[3]])
			// A range goes up, and by a sensible step.
			previous := max(first, last)
			if n <= previous || n > previous+20 || (re == nextRange && !boundary(s, newEnd+m[1])) {
				continue
			}
			last, newEnd, found = n, newEnd+m[1], true
			break
		}
		if !found {
			return last, newEnd
		}
	}
}

type marker struct {
	start, end   int
	season       int
	episode      int
	endOfEpisode int
}

// findMarker finds the episode marker in a file name. season is that of the
// folder, or -1.
func findMarker(name string, season int) (marker, bool) {
	number := func(s string) int {
		n, _ := strconv.Atoi(s)
		return n
	}
	if m := sxxexx.FindStringSubmatchIndex(name); m != nil {
		out := marker{start: m[0], end: m[1], season: number(name[m[2]:m[3]]), episode: number(name[m[4]:m[5]])}
		out.endOfEpisode, out.end = moreEpisodes(name, out.end, out.episode, nextSeasonEpisode, nextRange)
		return out, true
	}
	if m := spoken.FindStringSubmatchIndex(name); m != nil {
		return marker{start: m[0], end: m[1], season: number(name[m[2]:m[3]]), episode: number(name[m[4]:m[5]])}, true
	}
	if m := nxnn.FindStringSubmatchIndex(name); m != nil && boundary(name, m[1]) || m != nil && nextX.MatchString(name[m[1]:]) {
		out := marker{start: m[0], end: m[1], season: number(name[m[2]:m[3]]), episode: number(name[m[4]:m[5]])}
		out.endOfEpisode, out.end = moreEpisodes(name, out.end, out.episode, nextX)
		return out, true
	}
	if season < 0 {
		return marker{}, false
	}
	for _, re := range []*regexp.Regexp{leading, labelled, dashed} {
		m := re.FindStringSubmatchIndex(name)
		if m == nil || (re != leading && !boundary(name, m[3])) {
			continue
		}
		out := marker{start: m[0], end: m[1], season: season, episode: number(name[m[2]:m[3]])}
		if re == labelled {
			out.endOfEpisode, out.end = moreEpisodes(name, out.end, out.episode, nextSeasonEpisode, nextRange)
		}
		return out, true
	}
	return marker{}, false
}

// episodeTitle is what follows the marker, up to the release tags.
func episodeTitle(rest string) string {
	rest = brackets.ReplaceAllString(rest, " ")
	if strings.HasPrefix(rest, ".") && !strings.Contains(rest, " ") {
		rest = strings.ReplaceAll(rest, ".", " ")
	}
	title := clean(strings.Join(untilTag(words(rest)), " "))
	if strings.Trim(title, "()0123456789 ") == "" {
		return ""
	}
	return title
}

// ParseEpisode reads the path of an episode file, relative to its library
// directory and written with "/". It reports false when the path names no
// episode.
func ParseEpisode(rel string) (EpisodeName, bool) {
	parts := strings.Split(rel, "/")
	file := parts[len(parts)-1]
	name := strings.TrimSuffix(file, path.Ext(file))
	dirs := parts[:len(parts)-1]

	seasonAt, season := -1, -1
	for i := len(dirs) - 1; i >= 0; i-- {
		if n, ok := seasonOfFolder(dirs[i]); ok {
			seasonAt, season = i, n
			break
		}
	}
	m, ok := findMarker(name, season)
	if !ok {
		return EpisodeName{}, false
	}
	out := EpisodeName{Season: m.season, Episode: m.episode, EndEpisode: m.endOfEpisode, Title: episodeTitle(name[m.end:])}

	folder := ""
	switch {
	case seasonAt > 0:
		folder = dirs[seasonAt-1]
	case seasonAt < 0 && len(dirs) > 0:
		folder = dirs[len(dirs)-1]
	}
	if folder != "" {
		folder = tmdbHint.ReplaceAllString(folder, " ")
		folder = imdbHint.ReplaceAllString(folder, " ")
		// A release folder: "Show.S01.1080p".
		folder = strings.Join(untilTag(words(seasonMarks.ReplaceAllString(folder, " "))), " ")
		if clean(folder) != "" {
			out.Show, out.ShowYear = titleYear(folder)
		}
	}
	if out.Show == "" {
		prefix := name[:m.start]
		if !strings.Contains(prefix, " ") {
			prefix = strings.ReplaceAll(prefix, ".", " ")
		}
		if clean(prefix) != "" {
			out.Show, out.ShowYear = titleYear(prefix)
		}
	}
	return out, out.Show != ""
}

// Key is the form in which titles are compared when looking for a movie or a
// show that is already in the catalog.
func Key(title string, year int) string {
	var b strings.Builder
	space := false
	for _, r := range strings.ToLower(strings.ReplaceAll(title, "&", " and ")) {
		switch {
		case r == '\'' || r == '’':
		case unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r):
			if space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			space = false
			b.WriteRune(r)
		default:
			space = true
		}
	}
	if b.Len() == 0 {
		b.WriteString(strings.ToLower(title))
	}
	if year != 0 {
		b.WriteString("|" + strconv.Itoa(year))
	}
	return b.String()
}

// SortTitle is a title without its leading article.
func SortTitle(title string) string {
	for _, article := range []string{"the ", "a ", "an "} {
		if len(title) > len(article) && strings.EqualFold(title[:len(article)], article) {
			return strings.TrimSpace(title[len(article):])
		}
	}
	return title
}
