package subtitles

import (
	"context"
	"net/url"
	"time"

	"github.com/ringmaster217/fractal/internal/delivery"
)

const (
	roleScheme = "urn:mpeg:dash:role:2011"
	// textBandwidth is nominal: the schema wants one, and text is next to
	// nothing.
	textBandwidth = 256
)

// ManifestSets is a delivery.SetsFunc: a set for each enabled track of an
// item, pointing at the file with its timing applied.
func (s *Service) ManifestSets(ctx context.Context, itemID string, query url.Values) ([]*delivery.AdaptationSet, time.Time, error) {
	tracks, err := s.TextTracks(ctx, itemID)
	if err != nil {
		return nil, time.Time{}, internal(err)
	}
	var (
		out      []*delivery.AdaptationSet
		modified time.Time
	)
	for _, t := range tracks {
		role := "subtitle"
		switch {
		case t.Forced:
			role = "forced-subtitle"
		case t.HearingImpaired:
			role = "caption"
		}
		out = append(out, &delivery.AdaptationSet{
			ContentType: "text", MimeType: "text/vtt", Lang: t.Language, Label: t.Label,
			Role: []delivery.Descriptor{{SchemeIDURI: roleScheme, Value: role}},
			Representations: []*delivery.Representation{{
				ID: t.ID, Bandwidth: textBandwidth,
				BaseURL: delivery.Address("subtitles/"+t.ID+".vtt", query, t.Revision),
			}},
		})
		if t.Modified.After(modified) {
			modified = t.Modified
		}
	}
	return out, modified, nil
}
