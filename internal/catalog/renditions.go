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
// is what the items are addressed by: "/v1/movies/" or "/v1/episodes/".
func fillPlayback(ctx context.Context, q store.Querier, path string, playback map[string]*fractalv1.PlaybackInfo) error {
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
		return err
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
			return err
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
	return nil
}
