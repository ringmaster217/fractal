import {
  durationInput,
  formatBitrate,
  formatBytes,
  formatDuration,
  formatTimecode,
  parseBytes,
  parseDuration,
  relativeTime,
} from './format';

describe('format', () => {
  it('writes durations', () => {
    expect([0, 32, 2700, 3600, 8460].map(formatDuration)).toEqual([
      '0s',
      '32s',
      '45m',
      '1h',
      '2h 21m',
    ]);
    expect([5, 1284, 6197].map(formatTimecode)).toEqual(['0:05', '21:24', '1:43:17']);
  });

  it('reads durations as they are typed', () => {
    const read = ['5m', '1h30m', '90 s', '2d', '45', '1.5h'].map(parseDuration);
    expect(read).toEqual([300, 5400, 90, 172800, 45, 5400]);
    for (const bad of ['', 'm', '5 minutes', '-5m', '5m3', '1w']) {
      expect(parseDuration(bad)).toBeNull();
    }
    for (const seconds of [0, 45, 300, 5400, 90061]) {
      expect(parseDuration(durationInput(seconds))).toBe(seconds);
    }
  });

  it('writes and reads sizes and rates', () => {
    expect([0, 999, 1000, 48_200_000_000, 999_999_999].map(formatBytes)).toEqual([
      '0 B',
      '999 B',
      '1.0 kB',
      '48.2 GB',
      '1.0 GB',
    ]);
    expect(formatBytes(3_200_000_000_000n)).toBe('3.2 TB');
    expect(['50 GB', '1.5tb', '1024'].map(parseBytes)).toEqual([50e9, 1.5e12, 1024]);
    expect(parseBytes('lots')).toBeNull();
    expect([28_400_000, 640_000].map(formatBitrate)).toEqual(['28.4 Mbps', '640 kbps']);
  });

  it('says how long ago', () => {
    const now = new Date('2026-08-10T12:00:00Z');
    const ago = (s: number) => relativeTime(new Date(now.getTime() - s * 1000), now);
    expect([5, 300, 7200, 172800].map(ago)).toEqual(['just now', '5m ago', '2h ago', '2d ago']);
    expect(ago(40 * 86400)).toContain('2026');
  });
});
