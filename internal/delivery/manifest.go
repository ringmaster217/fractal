package delivery

// The manifest, generated on every read from the renditions there are (spec
// section 10.1).

import (
	"cmp"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

const (
	timescale = 1_000_000 // segment durations are kept in microseconds

	roleScheme      = "urn:mpeg:dash:role:2011"
	channelScheme   = "urn:mpeg:dash:23003:3:audio_channel_configuration:2011"
	cicp            = "urn:mpeg:mpegB:cicp:"
	scte214         = "urn:scte:dash:scte214-extensions"
	profileLive     = "urn:mpeg:dash:profile:isoff-live:2011"
	profileMainList = "urn:mpeg:dash:profile:isoff-main:2011"
)

// SetsFunc adds the sets of something that is not a rendition to the manifest
// of an item: subtitles and trickplay. query is what URLs must carry besides
// their revision; modified is when what it describes last changed.
type SetsFunc func(ctx context.Context, itemID string, query url.Values) (sets []*AdaptationSet, modified time.Time, err error)

// AddSets registers fn. Call it before the service is used.
func (s *Service) AddSets(fn SetsFunc) { s.sets = append(s.sets, fn) }

// Address is a URL relative to the manifest, with its revision and whatever
// else it must carry. It may hold a $Number$ template.
func Address(path string, query url.Values, revision int64) string {
	q := url.Values{}
	for k, v := range query {
		q[k] = v
	}
	q.Set("v", strconv.FormatInt(revision, 10))
	return path + "?" + q.Encode()
}

func xsDuration(d time.Duration) string {
	return "PT" + strconv.FormatFloat(d.Seconds(), 'f', -1, 64) + "S"
}

// frameRate writes a rate as the schema wants it: a whole number or a ratio.
func frameRate(rate float64) string {
	switch whole := math.Round(rate); {
	case rate <= 0:
		return ""
	case math.Abs(rate-whole) < 0.001:
		return strconv.Itoa(int(whole))
	case math.Abs(rate*1.001-math.Round(rate*1.001)) < 0.001:
		return fmt.Sprintf("%d/1001", int(math.Round(rate*1.001))*1000)
	}
	return fmt.Sprintf("%d/1000", int(math.Round(rate*1000)))
}

func segmentTimeline(durations []int64) timeline {
	out := timeline{}
	for _, d := range durations {
		if n := len(out.S); n > 0 && out.S[n-1].D == d {
			out.S[n-1].R++
			continue
		}
		out.S = append(out.S, run{D: d})
	}
	if len(out.S) > 0 {
		out.S[0].T = new(int64)
	}
	return out
}

func total(durations []int64) (sum, longest time.Duration) {
	for _, us := range durations {
		d := time.Duration(us) * time.Microsecond
		sum, longest = sum+d, max(longest, d)
	}
	return sum, longest
}

// represent is how the player is to fetch one rendition.
func represent(r rendition, m *media, query url.Values) (*Representation, error) {
	name := r.name()
	out := &Representation{ID: name, Codecs: m.codec.name}
	if !r.single {
		out.SegmentTemplate = &segmentTemplate{
			Timescale: timescale, Initialization: Address(name+"/init.mp4", query, r.revision),
			Media: Address(name+"/seg-$Number%05d$.m4s", query, r.revision), StartNumber: 1,
		}
		timeline := segmentTimeline(r.durations)
		out.SegmentTemplate.Timeline = &timeline
		return out, nil
	}
	if len(m.segments) != len(r.durations) {
		return nil, fmt.Errorf("%w: %d segments where %d were made", errBadMP4, len(m.segments), len(r.durations))
	}
	file := Address(name+"/media.mp4", query, r.revision)
	span := func(b byteRange) string { return fmt.Sprintf("%d-%d", b.first, b.last) }
	list := &segmentList{
		Timescale: timescale, Initialization: initialization{SourceURL: file, Range: span(m.init)},
		Timeline: segmentTimeline(r.durations),
	}
	for _, seg := range m.segments {
		list.Segments = append(list.Segments, segmentURL{Media: file, MediaRange: span(seg)})
	}
	out.SegmentList = list
	return out, nil
}

// videoSet collects the rungs a player can switch between: those of one codec
// and one dynamic range.
type videoSet struct {
	codec        string
	dynamicRange fractalv1.VideoStream_DynamicRange
	set          *AdaptationSet
}

// signal says what kind of picture a set of HDR rungs holds.
func signal(set *AdaptationSet, info *fractalv1.VideoRendition) {
	transfer := ""
	switch {
	case info.DynamicRange == fractalv1.VideoStream_SDR:
		return // and a picture tonemapped to SDR is SDR
	case info.TransferCharacteristics == "arib-std-b67" || info.DynamicRange == fractalv1.VideoStream_HLG:
		transfer = "18"
	case info.TransferCharacteristics == "smpte2084" || info.DynamicRange == fractalv1.VideoStream_HDR10,
		info.DynamicRange == fractalv1.VideoStream_HDR10_PLUS:
		transfer = "16"
	}
	switch transfer {
	case "16":
		// A player that does not know PQ would show it wrong.
		set.Essential = []Descriptor{{cicp + "TransferCharacteristics", transfer}}
	case "18":
		set.Supplemental = []Descriptor{{cicp + "TransferCharacteristics", transfer}}
	default:
		return // Dolby Vision with no layer of its own says so in its codec
	}
	set.Supplemental = append(set.Supplemental,
		Descriptor{cicp + "ColourPrimaries", "9"}, Descriptor{cicp + "MatrixCoefficients", "9"})
}

// rank orders video sets: the better picture and the better codec first.
func (v videoSet) rank() int {
	ranges := map[fractalv1.VideoStream_DynamicRange]int{
		fractalv1.VideoStream_DOLBY_VISION: 0, fractalv1.VideoStream_HDR10_PLUS: 1, fractalv1.VideoStream_HDR10: 2,
		fractalv1.VideoStream_HLG: 3, fractalv1.VideoStream_SDR: 4,
	}
	codecs := map[string]int{"av1": 0, "hevc": 1, "h264": 2}
	return ranges[v.dynamicRange]*10 + codecs[v.codec]
}

// role is what an audio track is for, as far as its title tells.
func role(title string) string {
	title = strings.ToLower(title)
	switch {
	case strings.Contains(title, "commentary"):
		return "commentary"
	case strings.Contains(title, "description") || strings.Contains(title, "descriptive") || strings.Contains(title, "described"):
		return "description"
	}
	return ""
}

// audioSet is one track of the source in one codec and number of channels, which
// a player is not to switch between by bandwidth.
type audioSet struct {
	stream    int32
	channels  int32
	codec     string
	isDefault bool
	role      string
	set       *AdaptationSet
}

// Manifest is the MPD of an item, and when what it describes last changed.
// query is what every URL in it must carry besides the revision.
func (s *Service) Manifest(ctx context.Context, itemID string, movie bool, query url.Values) ([]byte, time.Time, error) {
	item, err := s.renditions(ctx, itemID, movie)
	if err != nil {
		return nil, time.Time{}, err
	}
	if len(item.renditions) == 0 {
		return nil, time.Time{}, &apierr.Error{
			Code: code.Code_FAILED_PRECONDITION, HTTP: http.StatusConflict, Message: "nothing has been transcoded yet",
		}
	}

	var (
		video    []videoSet
		audio    []audioSet
		modified time.Time
		duration time.Duration
		longest  time.Duration
		single   bool
		dolby    bool
		lost     error // why a rendition was left out
	)
	for _, r := range item.renditions {
		// A rendition that cannot be fetched is not advertised.
		m, err := s.media(ctx, r)
		var rep *Representation
		if err == nil {
			rep, err = represent(r, m, query)
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil, time.Time{}, err
			}
			s.log.Warn("leaving a rendition out of the manifest", "item", itemID, "rendition", r.name(), "error", err)
			lost = err
			continue
		}
		sum, most := total(r.durations)
		duration, longest, single = max(duration, sum), max(longest, most), single || r.single
		if at := time.UnixMicro(r.created); at.After(modified) {
			modified = at
		}

		if r.video {
			info := &fractalv1.VideoRendition{}
			if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(r.info), info); err != nil {
				return nil, time.Time{}, apierr.Internal(err)
			}
			rep.Bandwidth, rep.Width, rep.Height = max(info.BitrateBps, 1), info.Width, info.Height
			rep.FrameRate, rep.SAR = frameRate(info.FrameRate), "1:1"
			if m.codec.dolby != "" {
				dolby = true
				rep.SupplementalCodecs = m.codec.dolby
				rep.SupplementalProfiles = map[int]string{1: "db1p", 4: "db4h"}[m.codec.compatibility]
			}
			i := slices.IndexFunc(video, func(v videoSet) bool {
				return v.codec == info.VideoCodec && v.dynamicRange == info.DynamicRange
			})
			if i < 0 {
				set := &AdaptationSet{ContentType: "video", MimeType: "video/mp4", SegmentAlignment: true, StartWithSAP: 1}
				signal(set, info)
				video, i = append(video, videoSet{info.VideoCodec, info.DynamicRange, set}), len(video)
			}
			video[i].set.Representations = append(video[i].set.Representations, rep)
			continue
		}

		info := &fractalv1.AudioRendition{}
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(r.info), info); err != nil {
			return nil, time.Time{}, apierr.Internal(err)
		}
		rep.Bandwidth, rep.AudioSamplingRate = max(info.BitrateBps, 1), info.SampleRateHz
		rep.ChannelConfiguration = []Descriptor{{channelScheme, strconv.Itoa(int(info.Channels))}}
		i := slices.IndexFunc(audio, func(a audioSet) bool {
			return a.stream == r.stream && a.codec == info.Codec && a.channels == info.Channels
		})
		if i < 0 {
			set := &AdaptationSet{
				ContentType: "audio", MimeType: "audio/mp4", Lang: info.LanguageCode, SegmentAlignment: true, StartWithSAP: 1,
				Label: info.DisplayLabel,
			}
			audio, i = append(audio, audioSet{
				stream: r.stream, channels: info.Channels, codec: info.Codec, isDefault: info.IsDefault,
				role: role(item.titles[r.stream]), set: set,
			}), len(audio)
		}
		audio[i].set.Representations = append(audio[i].set.Representations, rep)
	}
	if len(video) == 0 && len(audio) == 0 {
		var e *apierr.Error
		if errors.As(lost, &e) {
			return nil, time.Time{}, lost
		}
		return nil, time.Time{}, apierr.New(code.Code_UNAVAILABLE, "the renditions cannot be read")
	}

	slices.SortStableFunc(video, func(a, b videoSet) int { return cmp.Compare(a.rank(), b.rank()) })
	// The default track first, in stereo before surround, as a player takes the
	// first that fits; of each language one is the main one.
	slices.SortStableFunc(audio, func(a, b audioSet) int {
		return cmp.Or(compareBool(a.role != "", b.role != ""), compareBool(b.isDefault, a.isDefault), cmp.Compare(a.stream, b.stream),
			cmp.Compare(a.channels, b.channels))
	})
	var sets []*AdaptationSet
	for _, v := range video {
		sets = append(sets, v.set)
	}
	main := map[string]int32{}
	for _, a := range audio {
		value := a.role
		if value == "" {
			if stream, ok := main[a.set.Lang]; ok && stream != a.stream {
				value = "alternate"
			} else {
				value, main[a.set.Lang] = "main", a.stream
			}
		}
		a.set.Role = []Descriptor{{roleScheme, value}}
		sets = append(sets, a.set)
	}
	for _, fn := range s.sets {
		more, at, err := fn(ctx, itemID, query)
		if err != nil {
			return nil, time.Time{}, err
		}
		sets = append(sets, more...)
		if at.After(modified) {
			modified = at
		}
	}
	images, at, err := s.trickplaySets(ctx, itemID, movie, query, duration)
	if err != nil {
		return nil, time.Time{}, err
	}
	sets = append(sets, images...)
	if at.After(modified) {
		modified = at
	}
	for i, set := range sets {
		set.ID = i
		slices.SortStableFunc(set.Representations, func(a, b *Representation) int { return cmp.Compare(a.Bandwidth, b.Bandwidth) })
	}

	doc := mpd{
		Namespace: "urn:mpeg:dash:schema:mpd:2011", Profiles: profileLive, Type: "static",
		MediaPresentationDuration: xsDuration(duration), MaxSegmentDuration: xsDuration(longest), MinBufferTime: "PT4S",
		Period: period{ID: "0", Start: "PT0S", Sets: sets},
	}
	if single {
		// Segments listed by range are not of the live profile.
		doc.Profiles = profileMainList
	}
	if dolby {
		doc.SCTE214 = scte214
	}
	body, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, time.Time{}, apierr.Internal(err)
	}
	return append([]byte(xml.Header), append(body, '\n')...), modified, nil
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

// audioTitles are what the source calls its audio streams.
func audioTitles(source string) (map[int32]string, error) {
	var streams struct {
		Audio []struct {
			Title       string `json:"title"`
			StreamIndex int32  `json:"streamIndex"`
		} `json:"audio"`
	}
	if err := json.Unmarshal([]byte(source), &streams); err != nil {
		return nil, err
	}
	out := map[int32]string{}
	for _, a := range streams.Audio {
		out[a.StreamIndex] = a.Title
	}
	return out, nil
}
