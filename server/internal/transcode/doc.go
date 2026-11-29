// Package transcode encodes source media into a CMAF (fragmented MP4) bitrate
// ladder ahead of time. Not yet implemented.
//
// Output must stay manifest-agnostic so additional manifest formats can be
// added later without re-transcoding:
//
//   - one init segment plus separate media segment files per rendition
//     (no single-file byte-range addressing)
//   - keyframes aligned across all renditions with a fixed segment duration
//   - audio in separate (demuxed) tracks, one per language
//   - H.264 baseline rung; HEVC/AV1 only as additional rungs; AAC audio
//   - subtitles as sidecar WebVTT files
package transcode
