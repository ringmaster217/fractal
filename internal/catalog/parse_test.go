package catalog

import "testing"

func TestParseMovie(t *testing.T) {
	for rel, want := range map[string]MovieName{
		"Arrival (2016).mkv":                                         {Title: "Arrival", Year: 2016},
		"Arrival (2016)/Arrival (2016).mkv":                          {Title: "Arrival", Year: 2016},
		"Arrival (2016)/movie.mkv":                                   {Title: "Arrival", Year: 2016},
		"Arrival (2016)/arrival-1080p.mkv":                           {Title: "Arrival", Year: 2016},
		"Arrival.2016.1080p.BluRay.x264-GROUP.mkv":                   {Title: "Arrival", Year: 2016},
		"arrival_2016_720p.mp4":                                      {Title: "arrival", Year: 2016},
		"Arrival 2016.mkv":                                           {Title: "Arrival", Year: 2016},
		"Arrival.mkv":                                                {Title: "Arrival"},
		"2001 A Space Odyssey (1968).mkv":                            {Title: "2001 A Space Odyssey", Year: 1968},
		"2001.A.Space.Odyssey.1968.2160p.UHD.mkv":                    {Title: "2001 A Space Odyssey", Year: 1968},
		"1917 (2019).mkv":                                            {Title: "1917", Year: 2019},
		"1917.mkv":                                                   {Title: "1917"},
		"Blade Runner 2049 (2017).mkv":                               {Title: "Blade Runner 2049", Year: 2017},
		"Blade.Runner.2049.2017.1080p.mkv":                           {Title: "Blade Runner 2049", Year: 2017},
		"Blade Runner (1982) [1080p] [Final Cut].mkv":                {Title: "Blade Runner", Year: 1982},
		"[REC] (2007).mkv":                                           {Title: "REC", Year: 2007},
		"Charlotte's Web (1973).mkv":                                 {Title: "Charlotte's Web", Year: 1973},
		"The.Dark.Knight.2008.PROPER.1080p.BluRay.mkv":               {Title: "The Dark Knight", Year: 2008},
		"Dune Part Two (2024) {tmdb-693134}.mkv":                     {Title: "Dune Part Two", Year: 2024, TmdbID: 693134},
		"Heat (1995) {imdb-tt0113277}/Heat.mkv":                      {Title: "Heat", Year: 1995, ImdbID: "tt0113277"},
		"Heat (1995) [tmdbid=949].mkv":                               {Title: "Heat", Year: 1995, TmdbID: 949},
		"Spider-Man - No Way Home (2021).mkv":                        {Title: "Spider-Man - No Way Home", Year: 2021},
		"Amélie (2001).mkv":                                          {Title: "Amélie", Year: 2001},
		"Mr. & Mrs. Smith (2005).mkv":                                {Title: "Mr. & Mrs. Smith", Year: 2005},
		"Collections/Alien Quadrilogy/Aliens (1986) Remux-2160p.mkv": {Title: "Aliens", Year: 1986},
		"Parasite.KOREAN.1080p.WEBRip.mkv":                           {Title: "Parasite KOREAN"},
	} {
		if got := ParseMovie(rel); got != want {
			t.Errorf("ParseMovie(%q) = %+v, want %+v", rel, got, want)
		}
	}
}

func TestParseEpisode(t *testing.T) {
	bb := func(season, episode int, title string) EpisodeName {
		return EpisodeName{Show: "Breaking Bad", Season: season, Episode: episode, Title: title}
	}
	multi := func(e EpisodeName, end int) EpisodeName { e.EndEpisode = end; return e }
	for rel, want := range map[string]EpisodeName{
		"Breaking Bad/Season 1/Breaking Bad - S01E05 - Gray Matter.mkv":    bb(1, 5, "Gray Matter"),
		"Breaking Bad/Season 01/Breaking.Bad.S01E05.Gray.Matter.720p.mkv":  bb(1, 5, "Gray Matter"),
		"Breaking Bad/S01/s01e05.mkv":                                      bb(1, 5, ""),
		"Breaking Bad/Series 1/breaking bad s1e5.mkv":                      bb(1, 5, ""),
		"Breaking Bad/Season 1/Breaking Bad S01.E05.mkv":                   bb(1, 5, ""),
		"Breaking Bad/Season 1/Breaking Bad - 1x05 - Gray Matter.mkv":      bb(1, 5, "Gray Matter"),
		"Breaking.Bad.S01E05.1080p.BluRay.x264.mkv":                        bb(1, 5, ""),
		"Breaking Bad - 1x05.mkv":                                          bb(1, 5, ""),
		"Breaking Bad/Breaking Bad S02E03.mkv":                             bb(2, 3, ""),
		"Breaking Bad/Season 2/03 - Bit by a Dead Bee.mkv":                 bb(2, 3, "Bit by a Dead Bee"),
		"Breaking Bad/Season 2/03.mkv":                                     bb(2, 3, ""),
		"Breaking Bad/Season 2/Episode 3.mkv":                              bb(2, 3, ""),
		"Breaking Bad/Season 2/E03 - Title.mkv":                            bb(2, 3, "Title"),
		"Breaking Bad/Season 2/Breaking Bad - 03 - Title.mkv":              bb(2, 3, "Title"),
		"Breaking Bad/Season 1/Breaking Bad Season 1 Episode 5.mkv":        bb(1, 5, ""),
		"Breaking Bad/Season 1/Breaking Bad - S01E01E02 - Pilot.mkv":       multi(bb(1, 1, "Pilot"), 2),
		"Breaking Bad/Season 1/Breaking Bad - S01E01-E02.mkv":              multi(bb(1, 1, ""), 2),
		"Breaking Bad/Season 1/Breaking Bad - S01E01-03 - Three.mkv":       multi(bb(1, 1, "Three"), 3),
		"Breaking Bad/Season 1/Breaking Bad 1x01-1x02.mkv":                 bb(1, 1, "1x02"),
		"Breaking Bad/Season 1/Breaking Bad - 1x01-02.mkv":                 multi(bb(1, 1, ""), 2),
		"Breaking Bad/Specials/Breaking Bad - S00E01 - Good Cop.mkv":       bb(0, 1, "Good Cop"),
		"Breaking Bad/Specials/02 - Wedding Day.mkv":                       bb(0, 2, "Wedding Day"),
		"Breaking Bad/Season 0/Breaking Bad S00E03.mkv":                    bb(0, 3, ""),
		"Breaking.Bad.S01.1080p.WEB-DL/Breaking.Bad.S01E05.mkv":            bb(1, 5, ""),
		"Breaking Bad/Season 1/Breaking Bad - S01E05 - 1920x1080 test.mkv": bb(1, 5, "1920x1080 test"),
		"Drama/Breaking Bad/Season 1/S01E05.mkv":                           bb(1, 5, ""),
		"Doctor Who (2005)/Season 1/Doctor Who - S01E01 - Rose.mkv":        {Show: "Doctor Who", ShowYear: 2005, Season: 1, Episode: 1, Title: "Rose"},
		"The Office (US) {tmdb-2316}/Season 3/S03E01.mkv":                  {Show: "The Office (US)", Season: 3, Episode: 1},
		"9-1-1/Season 1/9-1-1 - S01E01 - Pilot.mkv":                        {Show: "9-1-1", Season: 1, Episode: 1, Title: "Pilot"},
		"24/Season 1/24 - S01E01.mkv":                                      {Show: "24", Season: 1, Episode: 1},
		"Season 1/Lost - S01E01.mkv":                                       {Show: "Lost", Season: 1, Episode: 1},
		"Cosmos/Season 2014/Cosmos - S2014E01.mkv":                         {},
		"One Piece/Season 1/One Piece - 105.mkv":                           {Show: "One Piece", Season: 1, Episode: 105},
	} {
		got, ok := ParseEpisode(rel)
		if ok != (want != EpisodeName{}) || got != want {
			t.Errorf("ParseEpisode(%q) = %+v, %v; want %+v", rel, got, ok, want)
		}
	}
	for _, rel := range []string{"Breaking Bad/poster.mkv", "Breaking Bad/Season 1/behind the scenes.mkv", "Breaking Bad/1080p.mkv", "Arrival (2016).mkv"} {
		if got, ok := ParseEpisode(rel); ok {
			t.Errorf("ParseEpisode(%q) = %+v, want none", rel, got)
		}
	}
}

func TestKeyAndSortTitle(t *testing.T) {
	if Key("Mr. & Mrs. Smith", 2005) != Key("mr and mrs smith", 2005) || Key("Heat", 1995) == Key("Heat", 0) {
		t.Error("Key")
	}
	if Key("Marvel's Agents", 0) != Key("Marvels Agents", 0) || Key("!!!", 0) != "!!!" {
		t.Error("Key punctuation")
	}
	for in, want := range map[string]string{"The Wire": "Wire", "A Ghost Story": "Ghost Story", "An Education": "Education", "Theatre": "Theatre", "The": "The"} {
		if got := SortTitle(in); got != want {
			t.Errorf("SortTitle(%q) = %q, want %q", in, got, want)
		}
	}
}
