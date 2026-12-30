// Times within a video as people read and type them, and the cues of WebVTT.

import { type TimingAdjustment } from '@gen/fractal/v1/subtitle_pb';

import { seconds } from '../../../shared/format';

/** "1:02:03.450", to the millisecond. */
export function timecode(value: number): string {
  const total = Math.max(0, Math.round(value * 1000));
  const two = (n: number) => String(n).padStart(2, '0');
  const h = Math.floor(total / 3_600_000);
  const m = Math.floor(total / 60_000) % 60;
  const s = Math.floor(total / 1000) % 60;
  const ms = total % 1000;
  return `${h}:${two(m)}:${two(s)}${ms ? `.${String(ms).padStart(3, '0')}` : ''}`;
}

/** Reads "1:02:03.45", "2:03" or "90.5" as seconds; null for anything else. */
export function parseTimecode(text: string): number | null {
  const match = /^(?:(?:(\d+):)?(\d{1,2}):)?(\d+(?:[.,]\d+)?)$/.exec(text.trim());
  if (!match) {
    return null;
  }
  const [, hours = '0', minutes = '0', rest] = match;
  return Number(hours) * 3600 + Number(minutes) * 60 + Number(rest.replace(',', '.'));
}

/** Seconds as a protobuf Duration, to the millisecond. */
export function toDuration(value: number): { seconds: bigint; nanos: number } {
  const ms = Math.round(value * 1000);
  return { seconds: BigInt(Math.trunc(ms / 1000)), nanos: (ms % 1000) * 1_000_000 };
}

/** A shift as it is said: "+1.5 s", "−2.4 s". */
export function shift(value: number): string {
  const size = Math.round(Math.abs(value) * 1000) / 1000;
  return `${value < 0 ? '−' : '+'}${size} s`;
}

export interface Timing {
  offset: number;
  rate: number;
  anchor: number;
}

export function timingOf(timing?: TimingAdjustment): Timing {
  return {
    offset: seconds(timing?.offset),
    rate: timing?.rateFactor || 1,
    anchor: seconds(timing?.anchorTime),
  };
}

/** When a cue the file has at a time is shown (spec section 6.1). */
export function shown(original: number, timing: Timing): number {
  return Math.max(0, timing.anchor + (original - timing.anchor) * timing.rate + timing.offset);
}

export interface Cue {
  start: number;
  end: number;
  text: string;
}

export function parseVtt(vtt: string): Cue[] {
  const cues: Cue[] = [];
  for (const block of vtt.replace(/\r\n?/g, '\n').split(/\n{2,}/)) {
    const lines = block.split('\n');
    const at = lines.findIndex((line) => line.includes('-->'));
    if (at < 0) {
      continue;
    }
    const [from, to] = lines[at].split('-->');
    const start = parseTimecode(from.trim());
    const end = parseTimecode(to.trim().split(/\s/)[0]);
    const text = lines
      .slice(at + 1)
      .join(' ')
      .replace(/<[^>]*>/g, '')
      .replace(/&lt;/g, '<')
      .replace(/&gt;/g, '>')
      .replace(/&nbsp;/g, ' ')
      .replace(/&amp;/g, '&')
      .trim();
    if (start !== null && end !== null && text) {
      cues.push({ start, end, text });
    }
  }
  return cues;
}
