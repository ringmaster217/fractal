import { type PlaybackInfo } from '@gen/fractal/v1/media_pb';

/** A codec string of each kind a profile can make, to ask the browser about. */
const VIDEO: Record<string, string> = {
  h264: 'avc1.640028',
  hevc: 'hvc1.1.6.L120.90',
  av1: 'av01.0.08M.08',
  vp9: 'vp09.00.40.08',
};
const AUDIO: Record<string, string> = {
  aac: 'mp4a.40.2',
  ac3: 'ac-3',
  eac3: 'ec-3',
  opus: 'opus',
  flac: 'flac',
};
const NAMES: Record<string, string> = {
  h264: 'H.264',
  hevc: 'HEVC',
  av1: 'AV1',
  vp9: 'VP9',
  aac: 'AAC',
  ac3: 'Dolby Digital',
  eac3: 'Dolby Digital Plus',
  opus: 'Opus',
  flac: 'FLAC',
};

export type Supports = (mime: string) => boolean;

/**
 * Why this browser cannot play any copy there is, or an empty string. A codec
 * that is not known here is left for the player to try.
 */
export function unsupported(playback: PlaybackInfo | undefined, supports: Supports): string {
  const check = (type: string, table: Record<string, string>, codecs: string[]) => {
    const playable = codecs.some(
      (codec) => !table[codec] || supports(`${type}/mp4; codecs="${table[codec]}"`),
    );
    if (playable || !codecs.length) {
      return '';
    }
    const names = [...new Set(codecs.map((codec) => NAMES[codec] ?? codec))].join(' or ');
    return `This browser cannot play ${names} ${type}. Try another browser, or transcode it with a profile this one plays, such as ${type === 'video' ? 'H.264' : 'AAC'}.`;
  };
  return (
    check('video', VIDEO, playback?.videoRenditions.map((r) => r.videoCodec) ?? []) ||
    check('audio', AUDIO, playback?.audioRenditions.map((r) => r.codec) ?? [])
  );
}

/** What the browser says of a type, or yes where it cannot be asked. */
export const browserSupports: Supports = (mime) =>
  typeof MediaSource === 'undefined' || MediaSource.isTypeSupported(mime);
