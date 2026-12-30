package catalog

// What an item's renditions say in its PlaybackInfo. The transcode package
// writes them.

import (
	"cmp"
	"context"
	"slices"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

// fillPlayback adds the renditions of items to their playback information. path
// is what the items are addressed by: "/v1/movies/" or "/v1/episodes/". It
// also says which embedded subtitle streams have tracks, for markExtracted.
func fillPlayback(ctx context.Context, q store.Querier, path string, playback map[string]*fractalv1.PlaybackInfo) (
	extracted, error,
) {
	ids := make([]string, 0, len(playback))
	for id := range playback {
		ids = append(ids, id)
	}
	type row struct {
		item, info, location string
		kind                 int32
		size, created        int64
	}
	rows, err := collect(ctx, q, `SELECT item_id, info, storage_location_id, kind, size_bytes, create_time FROM renditions
		WHERE item_id IN (SELECT value FROM json_each(?)) ORDER BY item_id, stream_index, profile_id`, []any{jsonList(ids)},
		func(sc store.Scanner) (r row, err error) {
			return r, sc.Scan(&r.item, &r.info, &r.location, &r.kind, &r.size, &r.created)
		})
	if err != nil {
		return nil, err
	}
	streams, err := subtitleTracks(ctx, q, ids, playback)
	if err != nil {
		return nil, err
	}
	sets, err := trickplaySets(ctx, q, path, ids)
	if err != nil {
		return nil, err
	}
	for id, info := range sets {
		playback[id].Trickplay = info
	}
	transcribed, err := collect(ctx, q, "SELECT item_id FROM transcripts WHERE item_id IN (SELECT value FROM json_each(?))",
		[]any{jsonList(ids)}, func(sc store.Scanner) (id string, err error) { return id, sc.Scan(&id) })
	if err != nil {
		return nil, err
	}
	for _, id := range transcribed {
		playback[id].HasTranscript = true
	}
	// Those a player is offered.
	marked, err := collect(ctx, q, `SELECT item_id, count(*) FROM markers
		WHERE enabled = 1 AND item_id IN (SELECT value FROM json_each(?)) GROUP BY item_id`,
		[]any{jsonList(ids)}, func(sc store.Scanner) (c itemCount, err error) { return c, sc.Scan(&c.item, &c.count) })
	if err != nil {
		return nil, err
	}
	for _, c := range marked {
		playback[c.item].MarkerCount = c.count
	}
	newest := map[string]int64{}
	for _, r := range rows {
		p := playback[r.item]
		var into proto.Message
		if r.kind == int32(fractalv1.TranscodeTask_RENDITION) {
			v := &fractalv1.VideoRendition{}
			p.VideoRenditions, into = append(p.VideoRenditions, v), v
		} else {
			a := &fractalv1.AudioRendition{}
			p.AudioRenditions, into = append(p.AudioRenditions, a), a
		}
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(r.info), into); err != nil {
			return nil, err
		}
		p.TotalSizeBytes += r.size
		if r.created > newest[r.item] {
			newest[r.item] = r.created
			p.StorageLocationId, p.LastTranscodeTime = r.location, timestamp(r.created)
		}
	}
	for id, p := range playback {
		if len(p.VideoRenditions)+len(p.AudioRenditions) == 0 {
			continue
		}
		p.ManifestPath = path + id + "/dash/manifest.mpd"
		// The best first.
		slices.SortStableFunc(p.VideoRenditions, func(a, b *fractalv1.VideoRendition) int {
			return cmp.Or(cmp.Compare(b.Height, a.Height), cmp.Compare(b.BitrateBps, a.BitrateBps))
		})
		for _, v := range p.VideoRenditions {
			if !slices.Contains(p.DynamicRanges, v.DynamicRange) {
				p.DynamicRanges = append(p.DynamicRanges, v.DynamicRange)
			}
		}
		for _, a := range p.AudioRenditions {
			if a.LanguageCode != "" && !slices.Contains(p.AudioLanguageCodes, a.LanguageCode) {
				p.AudioLanguageCodes = append(p.AudioLanguageCodes, a.LanguageCode)
			}
		}
	}
	return streams, nil
}

// The subtitle_tracks table is written by the subtitles package.

// extracted are the embedded streams of items that subtitle tracks were made
// of.
type extracted map[string][]int32

// subtitleTracks counts the tracks of items into their playback information.
func subtitleTracks(ctx context.Context, q store.Querier, ids []string, playback map[string]*fractalv1.PlaybackInfo) (
	extracted, error,
) {
	type row struct {
		item           string
		origin, stream int32
		enabled        bool
	}
	rows, err := collect(ctx, q, `SELECT item_id, origin, source_stream_index, enabled FROM subtitle_tracks
		WHERE item_id IN (SELECT value FROM json_each(?))`, []any{jsonList(ids)},
		func(sc store.Scanner) (r row, err error) {
			return r, sc.Scan(&r.item, &r.origin, &r.stream, &r.enabled)
		})
	if err != nil {
		return nil, err
	}
	out := extracted{}
	for _, r := range rows {
		if r.enabled {
			playback[r.item].SubtitleTrackCount++
		}
		if r.origin == int32(fractalv1.SubtitleTrack_EMBEDDED) {
			out[r.item] = append(out[r.item], r.stream)
		}
	}
	return out, nil
}

// markExtracted marks the streams of an item's source that have tracks.
func (e extracted) markExtracted(itemID string, source *fractalv1.MediaSource) {
	for _, s := range source.GetSubtitles() {
		if slices.Contains(e[itemID], s.StreamIndex) {
			s.ExtractionState = fractalv1.SubtitleStream_EXTRACTED
		}
	}
}

// itemCount is how many of something an item has.
type itemCount struct {
	item  string
	count int32
}
