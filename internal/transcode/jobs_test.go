package transcode

import (
	"slices"
	"testing"

	"github.com/ringmaster217/fractal/internal/filter/filtertest"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

func TestJobSpecExamples(t *testing.T) {
	for _, e := range filtertest.SpecExamples(t, "transcodeJobs") {
		if _, err := JobListSchema.Filter(e.Filter); err != nil {
			t.Errorf("%s: %v", e.Filter, err)
		}
	}
	for _, e := range filtertest.SpecExamples(t, "transcodeTasks") {
		if _, err := TaskListSchema.Filter(e.Filter); err != nil {
			t.Errorf("%s: %v", e.Filter, err)
		}
	}
}

func TestSelectAudio(t *testing.T) {
	stream := func(index int32, lang, title string, def bool) *fractalv1.AudioStream {
		return &fractalv1.AudioStream{StreamIndex: index, LanguageCode: lang, Title: title, IsDefault: def}
	}
	streams := []*fractalv1.AudioStream{
		stream(1, "fr", "", false), stream(2, "en-US", "", false), stream(3, "ja", "", true),
		stream(4, "en", "Commentary", false), stream(5, "de", "Audio Description", false),
	}
	type sel = fractalv1.AudioTrackSelection
	for _, test := range []struct {
		name string
		sel  *sel
		want []int32
	}{
		{"all", &sel{Mode: fractalv1.AudioTrackSelection_ALL}, []int32{1, 2, 3}},
		{"commentary too", &sel{Mode: fractalv1.AudioTrackSelection_ALL, IncludeCommentary: true}, []int32{1, 2, 3, 4, 5}},
		{"at most two", &sel{Mode: fractalv1.AudioTrackSelection_ALL, MaxTracks: 2}, []int32{1, 2}},
		{"default", &sel{Mode: fractalv1.AudioTrackSelection_DEFAULT_ONLY}, []int32{3}},
		{"by language", &sel{Mode: fractalv1.AudioTrackSelection_BY_LANGUAGE, LanguageCodes: []string{"en", "fr"}}, []int32{2, 1}},
		{"no such language", &sel{Mode: fractalv1.AudioTrackSelection_BY_LANGUAGE, LanguageCodes: []string{"zh"}}, []int32{3}},
		{"original and preferred", &sel{Mode: fractalv1.AudioTrackSelection_ORIGINAL_PLUS_PREFERRED, LanguageCodes: []string{"en", "ja"}},
			[]int32{3, 2}},
	} {
		var got []int32
		for _, s := range selectAudio(streams, test.sel) {
			got = append(got, s.StreamIndex)
		}
		if !slices.Equal(got, test.want) {
			t.Errorf("%s: %v, want %v", test.name, got, test.want)
		}
	}
	if got := selectAudio(nil, &sel{}); got != nil {
		t.Errorf("no audio: %v", got)
	}
}
