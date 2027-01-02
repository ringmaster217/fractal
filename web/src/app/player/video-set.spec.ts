import { forScreen, type VideoSet } from './video-set';

const transfer = (value: string) => [
  { schemeIdUri: 'urn:mpeg:mpegB:cicp:TransferCharacteristics', value },
];

function set(id: string, height: number, more: Partial<VideoSet> = {}) {
  return {
    id,
    type: 'video',
    codec: 'video/mp4;codecs="hvc1.2.4.L150.90"',
    bitrateList: [
      { width: 854, height: 480 },
      { width: (height * 16) / 9, height },
    ],
    ...more,
  };
}

// In the order of a manifest: HDR first, then the better codec.
const av1Hdr = set('av1-hdr', 1080, { essentialProperties: transfer('16') });
const hevcHdr = set('hevc-hdr', 2160, { essentialProperties: transfer('16') });
const hlg = set('hlg', 1080, { supplementalProperties: transfer('18') });
const hevc = set('hevc', 1080);
const h264 = set('h264', 1080);
const all = [av1Hdr, hevcHdr, hlg, hevc, h264];

const first = (sets: ReturnType<typeof set>[], hdrScreen: boolean) =>
  forScreen(sets, hdrScreen)[0].id;

describe('forScreen', () => {
  it('takes SDR for an SDR screen, the better codec of equals', () => {
    expect(first(all, false)).toBe('hevc');
  });

  it('takes the largest HDR picture for an HDR screen', () => {
    expect(first(all, true)).toBe('hevc-hdr');
    expect(first([av1Hdr, hlg, h264], true)).toBe('av1-hdr');
    expect(first([hlg, h264], true)).toBe('hlg');
  });

  it('knows Dolby Vision by its codec', () => {
    const dolby = set('dolby', 1080, { codec: 'video/mp4;codecs="dvh1.05.06"' });
    expect(first([dolby, h264], true)).toBe('dolby');
    expect(first([dolby, h264], false)).toBe('h264');
  });

  it('takes what there is when nothing suits the screen', () => {
    expect(first([h264], true)).toBe('h264');
    expect(first([av1Hdr, hevcHdr], false)).toBe('hevc-hdr');
  });

  it('leaves audio as it is', () => {
    const sets = [
      { type: 'audio', bitrateList: [] },
      { type: 'audio', bitrateList: [{ height: 1 }] },
    ];
    expect(forScreen(sets, false)).toBe(sets);
  });
});
