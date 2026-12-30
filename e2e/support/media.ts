// Small media and artwork, made with ffmpeg.

import { execFileSync } from 'node:child_process';
import { mkdirSync } from 'node:fs';
import { dirname } from 'node:path';

const ffmpeg = process.env.FRACTAL_FFMPEG_PATH ?? 'ffmpeg';

function run(...args: string[]): void {
  execFileSync(ffmpeg, ['-nostdin', '-v', 'error', '-y', ...args], { stdio: 'inherit' });
}

/** A clip with a moving picture and a tone, in H.264 and AAC. */
export function clip(path: string, seconds: number, tone = 440): void {
  mkdirSync(dirname(path), { recursive: true });
  run(
    ...['-f', 'lavfi', '-i', `testsrc2=size=640x360:rate=24:duration=${seconds}`],
    ...['-f', 'lavfi', '-i', `sine=frequency=${tone}:duration=${seconds}`],
    ...['-c:v', 'libx264', '-preset', 'ultrafast', '-pix_fmt', 'yuv420p', '-c:a', 'aac'],
    ...['-shortest', path],
  );
}

/** A picture of one colour. */
export function picture(path: string, colour: string, width: number, height: number): void {
  mkdirSync(dirname(path), { recursive: true });
  run('-f', 'lavfi', '-i', `color=c=${colour}:s=${width}x${height}`, '-frames:v', '1', path);
}
