package delivery

// The parts of an MPD the server writes (ISO/IEC 23009-1). The order of the
// fields is the order the schema requires.

import "encoding/xml"

// Descriptor is a property, role or channel configuration.
type Descriptor struct {
	SchemeIDURI string `xml:"schemeIdUri,attr"`
	Value       string `xml:"value,attr"`
}

type mpd struct {
	XMLName                   xml.Name `xml:"MPD"`
	Namespace                 string   `xml:"xmlns,attr"`
	SCTE214                   string   `xml:"xmlns:scte214,attr,omitempty"`
	Profiles                  string   `xml:"profiles,attr"`
	Type                      string   `xml:"type,attr"`
	MediaPresentationDuration string   `xml:"mediaPresentationDuration,attr"`
	MaxSegmentDuration        string   `xml:"maxSegmentDuration,attr"`
	MinBufferTime             string   `xml:"minBufferTime,attr"`
	Period                    period   `xml:"Period"`
}

type period struct {
	ID    string           `xml:"id,attr"`
	Start string           `xml:"start,attr"`
	Sets  []*AdaptationSet `xml:"AdaptationSet"`
}

// AdaptationSet is a set of interchangeable representations. Its ID is given
// when the manifest is put together.
type AdaptationSet struct {
	ID               int               `xml:"id,attr"`
	ContentType      string            `xml:"contentType,attr"`
	MimeType         string            `xml:"mimeType,attr"`
	Lang             string            `xml:"lang,attr,omitempty"`
	SegmentAlignment bool              `xml:"segmentAlignment,attr,omitempty"`
	StartWithSAP     int               `xml:"startWithSAP,attr,omitempty"`
	Essential        []Descriptor      `xml:"EssentialProperty,omitempty"`
	Supplemental     []Descriptor      `xml:"SupplementalProperty,omitempty"`
	Label            string            `xml:"Label,omitempty"`
	Role             []Descriptor      `xml:"Role,omitempty"`
	Representations  []*Representation `xml:"Representation"`
}

// Representation is one encoding of what its set holds.
type Representation struct {
	ID                   string           `xml:"id,attr"`
	Bandwidth            int64            `xml:"bandwidth,attr"`
	Codecs               string           `xml:"codecs,attr,omitempty"`
	Width                int32            `xml:"width,attr,omitempty"`
	Height               int32            `xml:"height,attr,omitempty"`
	FrameRate            string           `xml:"frameRate,attr,omitempty"`
	SAR                  string           `xml:"sar,attr,omitempty"`
	AudioSamplingRate    int32            `xml:"audioSamplingRate,attr,omitempty"`
	SupplementalCodecs   string           `xml:"scte214:supplementalCodecs,attr,omitempty"`
	SupplementalProfiles string           `xml:"scte214:supplementalProfiles,attr,omitempty"`
	ChannelConfiguration []Descriptor     `xml:"AudioChannelConfiguration,omitempty"`
	Essential            []Descriptor     `xml:"EssentialProperty,omitempty"`
	BaseURL              string           `xml:"BaseURL,omitempty"`
	SegmentList          *segmentList     `xml:"SegmentList,omitempty"`
	SegmentTemplate      *segmentTemplate `xml:"SegmentTemplate,omitempty"`
}

type segmentTemplate struct {
	Timescale      int64     `xml:"timescale,attr"`
	Duration       int64     `xml:"duration,attr,omitempty"` // of every segment, without a timeline
	Initialization string    `xml:"initialization,attr,omitempty"`
	Media          string    `xml:"media,attr"`
	StartNumber    int       `xml:"startNumber,attr"`
	Timeline       *timeline `xml:"SegmentTimeline,omitempty"`
}

type segmentList struct {
	Timescale      int64          `xml:"timescale,attr"`
	Initialization initialization `xml:"Initialization"`
	Timeline       timeline       `xml:"SegmentTimeline"`
	Segments       []segmentURL   `xml:"SegmentURL"`
}

type initialization struct {
	SourceURL string `xml:"sourceURL,attr"`
	Range     string `xml:"range,attr"`
}

type segmentURL struct {
	Media      string `xml:"media,attr"`
	MediaRange string `xml:"mediaRange,attr"`
}

type timeline struct {
	S []run `xml:"S"`
}

// run is segments of one duration, one after another.
type run struct {
	T *int64 `xml:"t,attr,omitempty"`
	D int64  `xml:"d,attr"`
	R int    `xml:"r,attr,omitempty"`
}
