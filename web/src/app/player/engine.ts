import { InjectionToken } from '@angular/core';

/** A sound or subtitle track the player can choose. */
export interface Track {
  id: string;
  /** BCP-47, or empty. */
  lang: string;
  label: string;
  /** Of subtitles: only what the sound does not say. */
  forced?: boolean;
  /** Of subtitles: with what is heard written out too. */
  hearingImpaired?: boolean;
}

export type Failure = 'codec' | 'network' | 'other';

export interface EngineEvents {
  /** The manifest has been read and the tracks are known. */
  ready: () => void;
  failed: (kind: Failure) => void;
}

export interface EngineOptions {
  /** 0 for no limit. */
  maxBitrateBps: number;
}

/**
 * What feeds a video element from a DASH manifest. Playing, pausing, seeking
 * and volume are the element's own.
 */
export interface Engine {
  load(url: string, startSeconds: number): void;
  audioTracks(): Track[];
  audioTrack(): string;
  selectAudio(id: string): void;
  textTracks(): Track[];
  selectText(id: string | null): void;
  destroy(): void;
}

export type EngineFactory = (
  video: HTMLVideoElement,
  events: EngineEvents,
  options: EngineOptions,
) => Promise<Engine>;

/** The dash.js engine, fetched when something is first played. */
export const PLAYER_ENGINE = new InjectionToken<EngineFactory>('player engine', {
  providedIn: 'root',
  factory: () => async (video, events, options) =>
    (await import('./dash')).dashEngine(video, events, options),
});
