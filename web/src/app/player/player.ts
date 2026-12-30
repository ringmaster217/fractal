import { computed, inject, Injectable, signal } from '@angular/core';
import { type MessageInitShape } from '@bufbuild/protobuf';
import { type MediaSource, type PlaybackInfo } from '@gen/fractal/v1/media_pb';
import { MovieSchema } from '@gen/fractal/v1/movie_pb';
import {
  CreatePlaybackSessionRequestSchema,
  CreatePlaybackSessionResponseSchema,
  type PlaybackSession,
  PlaybackSession_State,
  PlaybackSession_TerminationReason as Reason,
  PlaybackSessionSchema,
} from '@gen/fractal/v1/playback_session_pb';
import { EpisodeSchema, TvShowSchema } from '@gen/fractal/v1/tv_pb';
import { type UserPreferences } from '@gen/fractal/v1/user_pb';
import { type WatchState, WatchStateSchema } from '@gen/fractal/v1/watch_state_pb';

import { ApiClient, url } from '../core/api/client';
import { ApiError, errorMessage } from '../core/api/errors';
import { Auth } from '../core/auth/auth';
import { device } from '../core/auth/device';
import { STORAGE } from '../core/auth/tokens';
import { Events, type ServerEvent } from '../core/events';
import { Server } from '../core/server';
import { seconds } from '../shared/format';
import { type Engine, type Failure, PLAYER_ENGINE, type Track } from './engine';
import { browserSupports, unsupported } from './support';

export interface Target {
  kind: 'movie' | 'episode';
  id: string;
}

/** What is being played, in words. */
export interface Heading {
  title: string;
  subtitle: string;
}

/** Why nothing is playing. */
export interface Problem {
  message: string;
  /** Such as the devices holding the other streams. */
  details: string[];
  /** Whether playing again could work. */
  retry: boolean;
}

interface Item {
  heading: Heading;
  source?: MediaSource;
  playback?: PlaybackInfo;
  userState?: WatchState;
}

/** One playback session, from asking for it to its end. */
interface Stream {
  target: Target;
  state?: WatchState;
  sessionId: string;
  engine?: Engine;
  /** Where to start, in seconds. */
  startAt: number;
  /** The picture has moved: only then is a position worth keeping. */
  started: boolean;
  over: boolean;
  /** Whether it has already been begun again after timing out. */
  again: boolean;
  unwatch?: () => void;
  timer?: ReturnType<typeof setInterval>;
  ticks: number;
}

const REPORT_EVERY_MS = 10_000;
/** A paused stream says it is still there, in ticks of the above. */
const PAUSED_TICKS = 6;
const VOLUME_KEY = 'fractal.volume';

const REASONS: Partial<Record<Reason, string>> = {
  [Reason.ADMIN_TERMINATED]: 'Stopped by an administrator.',
  [Reason.USER_TERMINATED]: 'Stopped from another device.',
  [Reason.CLIENT_STOPPED]: 'Stopped from another device.',
  [Reason.CONCURRENT_STREAM_LIMIT]:
    'Stopped because another stream started and your stream limit was reached.',
  [Reason.PERMISSION_REVOKED]: 'You may no longer play this.',
  [Reason.SIGNED_OUT]: 'Stopped because you were signed out.',
  [Reason.ITEM_DELETED]: 'This was removed from the library.',
  [Reason.SERVER_SHUTDOWN]: 'The server shut down.',
  [Reason.IDLE_TIMEOUT]: 'Stopped after being left idle.',
  [Reason.TOKEN_EXPIRED]: 'The stream expired.',
};

const CODEC_PROBLEM =
  'This browser cannot play the format of this video. Try another browser, or transcode it with an H.264 profile.';

/**
 * What is playing, everywhere in the app: the video element, its playback
 * session and what the server is told of it. The player component shows it.
 */
@Injectable({ providedIn: 'root' })
export class Player {
  private readonly api = inject(ApiClient);
  private readonly auth = inject(Auth);
  private readonly events = inject(Events);
  private readonly server = inject(Server);
  private readonly storage = inject(STORAGE);
  private readonly createEngine = inject(PLAYER_ENGINE);

  /** Kept while the app runs, so that moving about does not interrupt it. */
  readonly video: HTMLVideoElement;

  readonly target = signal<Target | null>(null);
  readonly heading = signal<Heading>({ title: '', subtitle: '' });
  readonly mode = signal<'full' | 'mini'>('full');
  readonly open = computed(() => this.target() !== null);
  readonly full = computed(() => this.open() && this.mode() === 'full');
  readonly mini = computed(() => this.open() && this.mode() === 'mini');
  readonly problem = signal<Problem | null>(null);
  readonly loading = signal(false);
  readonly playing = signal(false);
  readonly position = signal(0);
  readonly duration = signal(0);
  readonly volume = signal(1);
  readonly muted = signal(false);
  /** The size of the picture as it is being received. */
  readonly size = signal({ width: 0, height: 0 });
  readonly audioTracks = signal<Track[]>([]);
  readonly audioTrack = signal('');
  readonly textTracks = signal<Track[]>([]);
  /** Empty when subtitles are off. */
  readonly textTrack = signal('');

  private stream?: Stream;

  constructor() {
    const video = document.createElement('video');
    video.playsInline = true;
    video.preload = 'auto';
    const saved = Number(this.storage.getItem(VOLUME_KEY) ?? 1);
    video.volume = saved >= 0 && saved <= 1 ? saved : 1;
    this.volume.set(video.volume);
    this.video = video;
    this.listen(video);
    window.addEventListener('pagehide', (event) => {
      if (event.persisted) {
        video.pause();
      } else {
        void this.close({ keepalive: true });
      }
    });
    document.addEventListener('visibilitychange', () => {
      if (document.visibilityState === 'hidden' && this.stream) {
        void this.report(this.stream, { keepalive: true });
      }
    });
  }

  /** Plays a title from where it was left, or from the start. */
  async play(target: Target, options: { fromStart?: boolean } = {}): Promise<void> {
    const current = this.stream;
    if (current && !current.over && same(current.target, target)) {
      this.mode.set('full');
      if (options.fromStart) {
        this.seek(0);
      }
      this.resume();
      return;
    }
    await this.begin(target, options.fromStart ? 0 : undefined);
  }

  /** Plays the same title again, after a problem. */
  async retry(): Promise<void> {
    const target = this.target();
    if (target) {
      await this.begin(target, this.position() || undefined);
    }
  }

  /** Stops and puts the player away. */
  async close(options: { keepalive?: boolean } = {}): Promise<void> {
    const ended = this.end(options);
    this.stream = undefined;
    this.target.set(null);
    this.problem.set(null);
    if (document.pictureInPictureElement === this.video) {
      void document.exitPictureInPicture().catch(() => undefined);
    }
    if (document.fullscreenElement) {
      void document.exitFullscreen().catch(() => undefined);
    }
    await ended;
  }

  toggle(): void {
    if (this.video.paused) {
      this.resume();
    } else {
      this.video.pause();
    }
  }

  seek(to: number): void {
    const end = this.duration() || to;
    const time = Math.min(Math.max(0, to), end);
    this.video.currentTime = time;
    this.position.set(time);
  }

  skip(by: number): void {
    this.seek(this.video.currentTime + by);
  }

  setVolume(volume: number): void {
    this.video.volume = Math.min(1, Math.max(0, volume));
    this.video.muted = false;
  }

  toggleMute(): void {
    this.video.muted = !this.video.muted;
  }

  selectAudio(id: string): void {
    const stream = this.stream;
    stream?.engine?.selectAudio(id);
    this.audioTrack.set(id);
    if (stream) {
      void this.report(stream);
    }
  }

  /** An empty ID turns subtitles off. */
  selectText(id: string): void {
    const stream = this.stream;
    stream?.engine?.selectText(id || null);
    this.textTrack.set(id);
    if (stream) {
      void this.report(stream);
    }
  }

  private resume(): void {
    // Refused when the browser wants a gesture first: the play button is one.
    void this.video.play()?.catch(() => undefined);
  }

  private async begin(target: Target, at?: number, again = false): Promise<void> {
    void this.end();
    const stream: Stream = {
      target,
      sessionId: '',
      startAt: 0,
      started: false,
      over: false,
      again,
      ticks: 0,
    };
    this.stream = stream;
    if (!same(this.target(), target)) {
      this.heading.set({ title: '', subtitle: '' });
      this.duration.set(0);
      this.mode.set('full');
    }
    this.target.set(target);
    this.problem.set(null);
    this.loading.set(true);
    this.playing.set(false);
    this.position.set(at ?? 0);
    this.size.set({ width: 0, height: 0 });
    this.audioTracks.set([]);
    this.audioTrack.set('');
    this.textTracks.set([]);
    this.textTrack.set('');
    try {
      await this.start(stream, at);
    } catch (error) {
      if (this.stream === stream) {
        const limit = error instanceof ApiError && error.status === 'RESOURCE_EXHAUSTED';
        const message = errorMessage(error);
        // The server's own limit has no devices to name, and repeats itself.
        const details = limit ? quota(error).filter((d) => d !== message) : [];
        this.fail(stream, message, true, details);
      }
    }
  }

  private async start(stream: Stream, at?: number): Promise<void> {
    const item = await this.read(stream.target);
    if (this.stream !== stream) {
      return;
    }
    this.heading.set(item.heading);
    this.duration.set(seconds(item.playback?.duration) || seconds(item.source?.duration));
    const cannot = unsupported(item.playback, browserSupports);
    if (cannot) {
      this.fail(stream, cannot, false);
      return;
    }
    stream.state = item.userState;
    stream.startAt = at ?? seconds(item.userState?.position);
    this.position.set(stream.startAt);

    const { kind, id } = stream.target;
    const created = await this.api.post(
      CreatePlaybackSessionResponseSchema,
      `${url`/v1/${kind + 's'}/${id}`}:createPlaybackSession`,
      {
        schema: CreatePlaybackSessionRequestSchema,
        value: {
          ...device(this.storage),
          clientName: 'fractal-web',
          clientVersion: this.server.info()?.version ?? '',
        },
      },
    );
    const sessionId = created.session!.id;
    if (this.stream !== stream) {
      // Given up on while it was being asked for.
      void this.patchSession(sessionId, { state: PlaybackSession_State.ENDED }, ['state']);
      return;
    }
    stream.sessionId = sessionId;
    this.watch(stream);

    const preferences = this.auth.user()?.preferences;
    const engine = await this.createEngine(
      this.video,
      {
        ready: () => this.ready(stream, preferences),
        failed: (kind) => void this.failed(stream, kind),
      },
      { maxBitrateBps: Number(preferences?.maxStreamingBitrateBps ?? 0) },
    );
    if (this.stream !== stream || stream.over) {
      engine.destroy();
      return;
    }
    stream.engine = engine;
    stream.timer = setInterval(() => this.tick(stream), REPORT_EVERY_MS);
    engine.load(created.manifestUrl, stream.startAt);
  }

  private async read(target: Target): Promise<Item> {
    if (target.kind === 'movie') {
      const movie = await this.api.get(MovieSchema, url`/v1/movies/${target.id}`);
      const year = movie.releaseDate?.year;
      return { ...movie, heading: { title: movie.title, subtitle: year ? String(year) : '' } };
    }
    const episode = await this.api.get(EpisodeSchema, url`/v1/episodes/${target.id}`);
    const show = await this.api
      .get(TvShowSchema, url`/v1/tvShows/${episode.tvShowId}`)
      .catch(() => undefined);
    const number = `S${two(episode.seasonNumber)}E${two(episode.episodeNumber)}`;
    return {
      ...episode,
      heading: {
        title: show?.title || episode.title,
        subtitle: `${number} · ${episode.title}`,
      },
    };
  }

  /** Puts the tracks the user wants on, now that they are known. */
  private ready(stream: Stream, preferences?: UserPreferences): void {
    const engine = stream.engine;
    if (this.stream !== stream || stream.over || !engine) {
      return;
    }
    const audio = engine.audioTracks();
    const text = engine.textTracks();
    this.audioTracks.set(audio);
    this.textTracks.set(text);
    this.loading.set(false);

    const saved = stream.state;
    // Else the manifest's first, which is the one to play by default; the
    // engine would go by bitrate.
    const wanted =
      inLanguage(audio, saved?.audioLanguageCode || preferences?.preferredAudioLanguage) ??
      audio[0];
    if (wanted && wanted.id !== engine.audioTrack()) {
      engine.selectAudio(wanted.id);
    }
    this.audioTrack.set(wanted?.id ?? engine.audioTrack());

    if (!text.length) {
      return;
    }
    // What was chosen for this title, or else what is chosen for them all.
    const chosen = saved?.lastPlayedTime
      ? saved.subtitlesEnabled
        ? text.find((t) => t.id === saved.subtitleTrackId)
        : undefined
      : defaultSubtitles(text, preferences, wanted?.lang);
    engine.selectText(chosen?.id ?? null);
    this.textTrack.set(chosen?.id ?? '');
  }

  private listen(video: HTMLVideoElement): void {
    // Events of a stream that is over arrive late: they are of no account.
    const on = (name: string, handle: (stream: Stream) => void) =>
      video.addEventListener(name, () => {
        if (this.stream && !this.stream.over) {
          handle(this.stream);
        }
      });
    on('play', (stream) => {
      this.playing.set(true);
      if (stream.started) {
        void this.patchState(stream, PlaybackSession_State.PLAYING);
      }
    });
    on('playing', (stream) => {
      this.playing.set(true);
      this.loading.set(false);
      if (!stream.started) {
        stream.started = true;
        void this.patchState(stream, PlaybackSession_State.PLAYING);
      }
    });
    on('pause', (stream) => {
      this.playing.set(false);
      if (stream.started && !video.ended) {
        void this.report(stream);
        void this.patchState(stream, PlaybackSession_State.PAUSED);
      }
    });
    on('waiting', () => this.loading.set(true));
    on('canplay', () => this.loading.set(false));
    on('timeupdate', () => this.position.set(video.currentTime));
    on('seeked', (stream) => {
      this.position.set(video.currentTime);
      if (stream.started) {
        void this.report(stream);
      }
    });
    on('durationchange', () => {
      if (Number.isFinite(video.duration) && video.duration > 0) {
        this.duration.set(video.duration);
      }
    });
    on('resize', () => this.size.set({ width: video.videoWidth, height: video.videoHeight }));
    on('ended', () => void this.close());
    video.addEventListener('volumechange', () => {
      this.volume.set(video.volume);
      this.muted.set(video.muted);
      this.storage.setItem(VOLUME_KEY, String(video.volume));
    });
  }

  private tick(stream: Stream): void {
    if (!stream.started || stream.over) {
      return;
    }
    if (!this.video.paused) {
      stream.ticks = 0;
      void this.report(stream);
    } else if (++stream.ticks % PAUSED_TICKS === 0) {
      void this.patchSession(
        stream.sessionId,
        { position: duration(this.video.currentTime) },
        ['position'],
        stream,
      );
    }
  }

  /** Keeps the watch state, and with it the session's position. */
  private async report(stream: Stream, options: { keepalive?: boolean } = {}): Promise<void> {
    if (!stream.started || stream.over) {
      return;
    }
    const { kind, id } = stream.target;
    const value: MessageInitShape<typeof WatchStateSchema> = {
      item: { case: kind === 'movie' ? 'movieId' : 'episodeId', value: id },
      position: duration(this.video.ended ? this.duration() : this.video.currentTime),
      playbackSessionId: stream.sessionId,
    };
    const mask = ['position'];
    // Only what is known, or a saved choice would be lost.
    const language = this.audioTracks().find((t) => t.id === this.audioTrack())?.lang;
    if (language) {
      value.audioLanguageCode = language;
      mask.push('audioLanguageCode');
    }
    if (this.textTracks().length) {
      value.subtitlesEnabled = this.textTrack() !== '';
      mask.push('subtitlesEnabled');
      if (this.textTrack()) {
        value.subtitleTrackId = this.textTrack();
        mask.push('subtitleTrackId');
      }
    }
    try {
      await this.api.patch(WatchStateSchema, url`/v1/users/me/watchStates/${id}`, value, mask, {
        query: { allowMissing: true },
        keepalive: options.keepalive,
      });
    } catch {
      // The next one says it again.
    }
  }

  private patchState(stream: Stream, state: PlaybackSession_State): Promise<void> {
    return this.patchSession(stream.sessionId, { state }, ['state'], stream);
  }

  private async patchSession(
    id: string,
    value: MessageInitShape<typeof PlaybackSessionSchema>,
    mask: string[],
    stream?: Stream,
    keepalive?: boolean,
  ): Promise<void> {
    try {
      await this.api.patch(PlaybackSessionSchema, url`/v1/playbackSessions/${id}`, value, mask, {
        keepalive,
      });
    } catch (error) {
      // Over without our having heard.
      if (stream && error instanceof ApiError && error.status === 'FAILED_PRECONDITION') {
        await this.check(stream);
      }
    }
  }

  private watch(stream: Stream): void {
    const user = this.auth.user();
    if (!user) {
      return;
    }
    stream.unwatch = this.events.watch([`users/${user.id}/playbackSessions`], {
      event: (event: ServerEvent) => {
        if (event.type === 'PLAYBACK_TERMINATED' && event.resourceId === stream.sessionId) {
          const payload = (event.payload ?? {}) as {
            terminationReason?: keyof typeof Reason;
            terminationMessage?: string;
          };
          this.terminated(
            stream,
            Reason[payload.terminationReason ?? 'TERMINATION_REASON_UNSPECIFIED'],
            payload.terminationMessage,
          );
        }
      },
      resync: () => void this.check(stream),
    });
  }

  /** Asks whether the session is still alive. Returns false if it is not. */
  private async check(stream: Stream): Promise<boolean> {
    let session: PlaybackSession;
    try {
      session = await this.api.get(
        PlaybackSessionSchema,
        url`/v1/playbackSessions/${stream.sessionId}`,
      );
    } catch {
      return true;
    }
    if (this.stream !== stream || stream.over) {
      return false;
    }
    switch (session.state) {
      case PlaybackSession_State.TERMINATED:
      case PlaybackSession_State.ENDED:
      case PlaybackSession_State.EXPIRED:
        this.terminated(stream, session.terminationReason, session.terminationMessage);
        return false;
      default:
        return true;
    }
  }

  private terminated(stream: Stream, reason: Reason, message?: string): void {
    if (this.stream !== stream || stream.over) {
      return;
    }
    const timedOut = reason === Reason.IDLE_TIMEOUT || reason === Reason.TOKEN_EXPIRED;
    if (timedOut && !stream.again) {
      // Left paused overnight, say: take up again where it was.
      stream.over = true;
      void this.begin(stream.target, this.video.currentTime || stream.startAt, true);
      return;
    }
    const text = REASONS[reason] ?? 'Playback was stopped.';
    stream.over = true;
    this.fail(stream, message ? `${text} “${message}”` : text, true);
  }

  private async failed(stream: Stream, kind: Failure): Promise<void> {
    if (this.stream !== stream || stream.over) {
      return;
    }
    if (kind === 'codec') {
      this.fail(stream, CODEC_PROBLEM, false);
      return;
    }
    // Errors that playback survives are not worth stopping for.
    if (kind === 'other' && stream.started && !this.video.error) {
      return;
    }
    if (await this.check(stream)) {
      if (this.stream === stream && !stream.over) {
        this.fail(
          stream,
          kind === 'network'
            ? 'Playback stopped because the server could not be reached.'
            : 'Something went wrong while playing.',
          true,
        );
      }
    }
  }

  private fail(stream: Stream, message: string, retry: boolean, details: string[] = []): void {
    void this.end();
    stream.over = true;
    this.loading.set(false);
    this.playing.set(false);
    this.problem.set({ message, details, retry });
    this.mode.set('full');
  }

  /** Ends the stream in hand, telling the server where it got to. */
  private end(options: { keepalive?: boolean } = {}): Promise<unknown> {
    const stream = this.stream;
    if (!stream) {
      return Promise.resolve();
    }
    clearInterval(stream.timer);
    stream.unwatch?.();
    const sent: Promise<void>[] = [];
    // A session the server ended takes no more reports.
    if (!stream.over && stream.sessionId) {
      sent.push(this.report(stream, options));
      sent.push(
        this.patchSession(
          stream.sessionId,
          { state: PlaybackSession_State.ENDED },
          ['state'],
          undefined,
          options.keepalive,
        ),
      );
    }
    stream.over = true;
    stream.engine?.destroy();
    stream.engine = undefined;
    return Promise.all(sent);
  }
}

function same(a: Target | null, b: Target): boolean {
  return a?.kind === b.kind && a.id === b.id;
}

function two(n: number): string {
  return String(n).padStart(2, '0');
}

function duration(time: number) {
  return { seconds: BigInt(Math.max(0, Math.floor(time))), nanos: 0 };
}

/** The first track in a language, matching "en-US" with "en". */
function inLanguage(tracks: Track[], language?: string): Track | undefined {
  const base = (tag: string) => tag.toLowerCase().split('-')[0];
  return language ? tracks.find((t) => base(t.lang) === base(language)) : undefined;
}

/** The subtitles to put on for a title nothing has been chosen for. */
function defaultSubtitles(
  tracks: Track[],
  preferences?: UserPreferences,
  audioLanguage?: string,
): Track | undefined {
  if (!preferences?.subtitlesEnabledByDefault) {
    // Those who want forced subtitles want them with the sound they hear.
    return preferences?.preferForcedSubtitles
      ? inLanguage(
          tracks.filter((t) => t.forced),
          audioLanguage,
        )
      : undefined;
  }
  const wanted = preferences.preferredSubtitleLanguage;
  const inWanted = tracks.filter((t) => inLanguage([t], wanted));
  const pool = inWanted.length ? inWanted : tracks;
  const fits = (t: Track) =>
    !!t.forced === preferences.preferForcedSubtitles &&
    (t.forced || !!t.hearingImpaired === preferences.preferHearingImpairedSubtitles);
  return pool.find(fits) ?? pool.find((t) => !t.forced) ?? pool[0];
}

/** What a QuotaFailure says is in the way. */
function quota(error: unknown): string[] {
  return (error as ApiError).details.flatMap((detail) =>
    ((detail['violations'] as { description?: string }[] | undefined) ?? []).flatMap((v) =>
      v.description ? [v.description] : [],
    ),
  );
}
