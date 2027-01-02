import { create, toJsonString } from '@bufbuild/protobuf';
import { type Timestamp, timestampDate } from '@bufbuild/protobuf/wkt';
import {
  type TranscodeCapabilities,
  TranscodeCapabilities_Availability as Availability,
} from '@gen/fractal/v1/capabilities_pb';
import {
  AudioEncodeSpec_Codec as AudioCodec,
  HardwareAccelerationSettings_Backend as Backend,
  HardwareAccelerationSettings_Mode as HardwareMode,
  VideoEncodeSpec_Codec as VideoCodec,
} from '@gen/fractal/v1/encoding_pb';
import {
  AudioTrackSelection_Mode as TrackMode,
  type TranscodeProfile,
  TranscodeProfile_DynamicRangeHandling as Dynamic,
  TranscodeProfile_Kind as Kind,
  TranscodeProfileSchema,
} from '@gen/fractal/v1/transcode_profile_pb';

import { relativeTime } from '../../shared/format';
import { labelText, readLabels } from '../workers/worker-data';

/** What the form holds: text as typed, and the choices made. */
export interface Draft {
  id: string;
  displayName: string;
  description: string;
  enabled: boolean;
  kind: Kind;

  videoCodec: VideoCodec;
  videoEncoder: string;
  width: string;
  height: string;
  videoKbps: string;
  maxKbps: string;
  crf: string;
  preset: string;
  pixelFormat: string;
  codecProfile: string;
  level: string;
  maxFrameRate: string;
  dynamicRange: Dynamic;
  skipIfSmaller: boolean;
  skipIfSdr: boolean;

  audioCodec: AudioCodec;
  audioEncoder: string;
  audioKbps: string;
  channels: number;
  sampleRate: number;
  trackMode: TrackMode;
  languages: string;
  maxTracks: string;
  commentary: boolean;
  maxChannels: number;

  singleFile: boolean;

  /** Whether the profile has its own hardware acceleration. */
  overrides: boolean;
  hardwareMode: HardwareMode;
  backends: Backend[];
  device: string;
  hardwareDecode: boolean;
  hardwareEncode: boolean;
  softwareFallback: boolean;
  hardwareCodecs: VideoCodec[];
  tonemapOnGpu: boolean;
  maxSessions: string;

  selector: string;
}

const text = (n: number) => (n ? String(n) : '');
const kbps = (bps: bigint) => text(Number(bps) / 1000);
const bps = (value: string) => BigInt(Math.round((Number(value) || 0) * 1000));
const whole = (value: string) => Math.trunc(Number(value) || 0);

export function draftOf(p: TranscodeProfile): Draft {
  const v = p.video;
  const a = p.audio;
  const t = p.audioTracks;
  const h = p.hardwareAccelerationOverride;
  return {
    id: p.id,
    displayName: p.displayName,
    description: p.description,
    enabled: p.enabled,
    kind: p.kind,

    videoCodec: v?.codec ?? VideoCodec.H264,
    videoEncoder: v?.encoder ?? '',
    width: text(v?.width ?? 0),
    height: text(v?.height ?? 0),
    videoKbps: kbps(v?.bitrateBps ?? 0n),
    maxKbps: kbps(v?.maxBitrateBps ?? 0n),
    crf: v?.crf === undefined ? '' : String(v.crf),
    preset: v?.preset ?? '',
    pixelFormat: v?.pixelFormat ?? '',
    codecProfile: v?.profile ?? '',
    level: v?.level ?? '',
    maxFrameRate: text(v?.maxFrameRate ?? 0),
    dynamicRange: p.dynamicRangeHandling || Dynamic.PASSTHROUGH_OR_TONEMAP,
    skipIfSmaller: p.skipIfSourceSmaller,
    skipIfSdr: p.skipIfSourceSdr,

    audioCodec: a?.codec ?? AudioCodec.AAC,
    audioEncoder: a?.encoder ?? '',
    audioKbps: kbps(a?.bitrateBps ?? 0n),
    channels: a?.channels ?? 0,
    sampleRate: a?.sampleRateHz ?? 0,
    trackMode: t?.mode || TrackMode.ALL,
    languages: t?.languageCodes.join(', ') ?? '',
    maxTracks: text(t?.maxTracks ?? 0),
    commentary: t?.includeCommentary ?? false,
    maxChannels: t?.maxChannels ?? 0,

    singleFile: p.packaging?.singleFileSegments ?? false,

    overrides: !!h,
    hardwareMode: h?.mode || HardwareMode.PREFERRED,
    backends: [...(h?.allowedBackends ?? [])],
    device: h?.device ?? '',
    hardwareDecode: h?.hardwareDecode ?? true,
    hardwareEncode: h?.hardwareEncode ?? true,
    softwareFallback: h?.allowSoftwareFallback ?? true,
    hardwareCodecs: [...(h?.hardwareCodecs ?? [])],
    tonemapOnGpu: h?.tonemapOnGpu ?? false,
    maxSessions: text(h?.maxConcurrentSessions ?? 0),

    selector: labelText(p.workerSelector),
  };
}

/** A profile as the form has it; a bad selector is left empty. */
export function profileOf(d: Draft): TranscodeProfile {
  const video = d.kind === Kind.VIDEO;
  return create(TranscodeProfileSchema, {
    id: d.id,
    displayName: d.displayName,
    description: d.description,
    enabled: d.enabled,
    kind: d.kind,
    video: video
      ? {
          codec: d.videoCodec,
          encoder: d.videoEncoder,
          width: whole(d.width),
          height: whole(d.height),
          bitrateBps: bps(d.videoKbps),
          maxBitrateBps: bps(d.maxKbps),
          crf: d.crf.trim() === '' ? undefined : whole(d.crf),
          preset: d.preset.trim(),
          pixelFormat: d.pixelFormat,
          profile: d.codecProfile.trim(),
          level: d.level.trim(),
          maxFrameRate: Number(d.maxFrameRate) || 0,
        }
      : undefined,
    dynamicRangeHandling: video ? d.dynamicRange : 0,
    skipIfSourceSmaller: d.skipIfSmaller,
    skipIfSourceSdr: video && d.skipIfSdr,
    audio: video
      ? undefined
      : {
          codec: d.audioCodec,
          encoder: d.audioEncoder,
          bitrateBps: bps(d.audioKbps),
          channels: d.channels,
          sampleRateHz: d.sampleRate,
        },
    audioTracks: video
      ? undefined
      : {
          mode: d.trackMode,
          languageCodes: d.languages
            .split(/[\s,]+/)
            .map((l) => l.trim())
            .filter((l) => l),
          maxTracks: whole(d.maxTracks),
          includeCommentary: d.commentary,
          maxChannels: d.maxChannels,
        },
    packaging: { singleFileSegments: d.singleFile },
    hardwareAccelerationOverride: d.overrides
      ? {
          mode: d.hardwareMode,
          allowedBackends: d.backends,
          device: d.device.trim(),
          hardwareDecode: d.hardwareDecode,
          hardwareEncode: d.hardwareEncode,
          allowSoftwareFallback: d.softwareFallback,
          hardwareCodecs: d.hardwareCodecs,
          tonemapOnGpu: d.tonemapOnGpu,
          maxConcurrentSessions: whole(d.maxSessions),
        }
      : undefined,
    workerSelector: readLabels(d.selector) ?? {},
  });
}

/** The fields an update may name, as the update mask writes them. */
const FIELDS = [
  'displayName',
  'description',
  'enabled',
  'video',
  'audio',
  'audioTracks',
  'packaging',
  'skipIfSourceSmaller',
  'skipIfSourceSdr',
  'dynamicRangeHandling',
  'hardwareAccelerationOverride',
  'workerSelector',
] as const;

/** The fields whose change makes what was made of a profile stale (§7.8). */
const ENCODING = ['video', 'audio', 'dynamicRangeHandling'];

/** The update mask that takes one draft to another. */
export function changes(from: Draft, to: Draft): string[] {
  const [a, b] = [profileOf(from), profileOf(to)];
  return FIELDS.filter((field) => only(a, field) !== only(b, field));
}

function only(p: TranscodeProfile, field: (typeof FIELDS)[number]): string {
  return toJsonString(
    TranscodeProfileSchema,
    create(TranscodeProfileSchema, { [field]: p[field] }),
  );
}

export function makesStale(from: Draft, to: Draft): boolean {
  return (
    changes(from, to).some((field) => ENCODING.includes(field)) ||
    from.singleFile !== to.singleFile ||
    (to.kind === Kind.AUDIO && from.maxChannels !== to.maxChannels)
  );
}

export interface Option {
  value: string;
  label: string;
}

const VIDEO_ENCODERS: Record<VideoCodec, RegExp> = {
  [VideoCodec.CODEC_UNSPECIFIED]: /^$/,
  [VideoCodec.H264]: /^(libx264|libopenh264|h264_)/,
  [VideoCodec.HEVC]: /^(libx265|hevc_)/,
  [VideoCodec.AV1]: /^(libsvtav1|libaom-av1|librav1e|av1_)/,
};

const AUDIO_ENCODERS: Record<AudioCodec, RegExp> = {
  [AudioCodec.CODEC_UNSPECIFIED]: /^$/,
  [AudioCodec.AAC]: /^(aac|libfdk_aac)/,
  [AudioCodec.OPUS]: /^(libopus|opus)/,
};

/**
 * The encoders that may be chosen for a codec. Those no connected worker has
 * are named as such, and the one chosen is always among them.
 */
export function encoders(
  capabilities: TranscodeCapabilities | null,
  chosen: string,
  codec: { video: VideoCodec } | { audio: AudioCodec },
): Option[] {
  const list = 'video' in codec ? capabilities?.videoEncoders : capabilities?.audioEncoders;
  const fits = 'video' in codec ? VIDEO_ENCODERS[codec.video] : AUDIO_ENCODERS[codec.audio];
  const options = (list ?? [])
    .filter((c) => fits.test(c.name))
    .map((c) => ({ value: c.name, label: c.name + unavailable(c) }));
  if (chosen && !options.some((o) => o.value === chosen)) {
    const note = capabilities ? ' (no worker has it)' : '';
    options.push({ value: chosen, label: chosen + note });
  }
  return [{ value: '', label: 'The server chooses' }, ...options];
}

export function unavailable(of: { availability: Availability; lastSeenTime?: Timestamp }): string {
  if (of.availability !== Availability.STALE) {
    return '';
  }
  const seen = of.lastSeenTime ? `, last seen ${relativeTime(timestampDate(of.lastSeenTime))}` : '';
  return ` (not connected${seen})`;
}

export const VIDEO_CODECS = [
  { value: VideoCodec.H264, label: 'H.264' },
  { value: VideoCodec.HEVC, label: 'HEVC' },
  { value: VideoCodec.AV1, label: 'AV1' },
];

export const AUDIO_CODECS = [
  { value: AudioCodec.AAC, label: 'AAC' },
  { value: AudioCodec.OPUS, label: 'Opus' },
];

export function summary(p: TranscodeProfile): string {
  const v = p.video;
  const a = p.audio;
  if (v) {
    const codec = VIDEO_CODECS.find((c) => c.value === v.codec)?.label;
    const rate = v.crf === undefined ? `${Number(v.bitrateBps) / 1e6} Mb/s` : `CRF ${v.crf}`;
    return `${codec} ${v.width}×${v.height}, ${rate}${v.encoder ? `, ${v.encoder}` : ''}`;
  }
  const codec = AUDIO_CODECS.find((c) => c.value === a?.codec)?.label;
  const channels = a?.channels ? `, ${a.channels} channels` : '';
  return `${codec} ${Number(a?.bitrateBps ?? 0n) / 1000} kb/s${channels}`;
}

/** Video before audio, then by codec, then smallest first. */
export function compareProfiles(a: TranscodeProfile, b: TranscodeProfile): number {
  return (
    Number(a.kind !== Kind.VIDEO) - Number(b.kind !== Kind.VIDEO) ||
    (a.video?.codec ?? a.audio?.codec ?? 0) - (b.video?.codec ?? b.audio?.codec ?? 0) ||
    (a.video?.height ?? 0) - (b.video?.height ?? 0) ||
    (a.video?.width ?? 0) - (b.video?.width ?? 0) ||
    Number((a.audio?.bitrateBps ?? 0n) - (b.audio?.bitrateBps ?? 0n)) ||
    a.displayName.localeCompare(b.displayName)
  );
}

export const kindName = (kind: Kind) => (kind === Kind.VIDEO ? 'Video' : 'Audio');
