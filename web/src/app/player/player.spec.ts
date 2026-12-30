import { TestBed } from '@angular/core/testing';
import { RouterTestingHarness } from '@angular/router/testing';

import { ALL_PERMISSIONS, error, FakeServer, user } from '../../testing/server';
import { appConfig } from '../app.config';
import { Auth } from '../core/auth/auth';
import { WEB_SOCKET } from '../core/events';
import { type Engine, type EngineEvents, PLAYER_ENGINE, type Track } from './engine';
import { Player } from './player';
import { unsupported } from './support';

class FakeEngine implements Engine {
  url = '';
  start = 0;
  audio = 'a1';
  text: string | null = null;
  destroyed = false;
  tracks: Track[] = [
    { id: 'a1', lang: 'en', label: 'English' },
    { id: 'a2', lang: 'ja', label: 'Japanese' },
  ];
  constructor(readonly events: EngineEvents) {}
  load(url: string, start: number) {
    this.url = url;
    this.start = start;
  }
  audioTracks = () => this.tracks;
  audioTrack = () => this.audio;
  selectAudio = (id: string) => (this.audio = id);
  subtitles: Track[] = [];
  textTracks = () => this.subtitles;
  selectText = (id: string | null) => (this.text = id);
  destroy = () => (this.destroyed = true);
}

const MOVIE = {
  id: 'm_heat',
  title: 'Heat',
  releaseDate: { year: 1995 },
  source: { duration: '600s', audio: [{}] },
  playback: { state: 'READY', videoRenditions: [{}], audioRenditions: [{}] },
  userState: { position: '120s', audioLanguageCode: 'ja' },
};
const SESSION = 'PATCH /v1/playbackSessions/ps_1';
const STATE = 'PATCH /v1/users/me/watchStates/m_heat';

describe('the player', () => {
  let server: FakeServer;
  let engines: FakeEngine[];
  let socket: {
    onmessage?: (m: { data: string }) => void;
    close(): void;
    send(): void;
  };
  /** What the video element says of itself. */
  let media: { currentTime: number; paused: boolean; ended: boolean };

  beforeEach(async () => {
    engines = [];
    server = new FakeServer()
      .signedIn()
      .on('GET /v1/serverInfo', { body: { serverName: 'Den', version: '1' } })
      .on('GET /v1/users/me', { body: user(ALL_PERMISSIONS) })
      .on('POST /v1/events:createTicket', { body: { ticket: 'et_1' } })
      .on('GET /v1/movies/m_heat', { body: MOVIE })
      .on('POST /v1/movies/m_heat:createPlaybackSession', {
        body: { session: { id: 'ps_1' }, manifestUrl: '/manifest.mpd?token=dt_1' },
      })
      .on(STATE, { body: {} })
      .on(SESSION, { body: {} });
    TestBed.configureTestingModule({
      providers: [
        ...appConfig.providers,
        server.providers(),
        {
          provide: WEB_SOCKET,
          useValue: () => {
            socket = { close: () => undefined, send: () => undefined };
            return socket as unknown as WebSocket;
          },
        },
        {
          provide: PLAYER_ENGINE,
          useValue: (_: HTMLVideoElement, events: EngineEvents) => {
            const engine = new FakeEngine(events);
            engines.push(engine);
            return Promise.resolve(engine);
          },
        },
      ],
    });
    await TestBed.inject(Auth).loadUser();
  });

  const settle = async () => {
    for (let i = 0; i < 5; i++) {
      await new Promise((resolve) => setTimeout(resolve));
    }
  };

  /** A player whose video element does as the test says. */
  function player(): Player {
    const player = TestBed.inject(Player);
    media = { currentTime: 0, paused: true, ended: false };
    for (const key of ['currentTime', 'paused', 'ended'] as const) {
      Object.defineProperty(player.video, key, {
        configurable: true,
        get: () => media[key],
        set: (value: never) => (media[key] = value),
      });
    }
    player.video.play = () => Promise.resolve();
    player.video.pause = () => undefined;
    return player;
  }

  const fire = async (player: Player, name: string, state: Partial<typeof media> = {}) => {
    Object.assign(media, state);
    player.video.dispatchEvent(new Event(name));
    await settle();
  };

  async function playing() {
    const p = player();
    await p.play({ kind: 'movie', id: 'm_heat' });
    engines[0].events.ready();
    await fire(p, 'playing', { paused: false, currentTime: 121 });
    return p;
  }

  const last = (route: string) => server.called(route).at(-1)!;

  afterEach(async () => {
    await TestBed.inject(Player).close();
    vi.useRealTimers();
  });

  it('opens a session and takes up where the title was left', async () => {
    const p = player();
    await p.play({ kind: 'movie', id: 'm_heat' });
    expect(last('POST /v1/movies/m_heat:createPlaybackSession').body).toMatchObject({
      clientName: 'fractal-web',
    });
    expect(engines[0].url).toBe('/manifest.mpd?token=dt_1');
    expect(engines[0].start).toBe(120);
    expect(p.heading()).toEqual({ title: 'Heat', subtitle: '1995' });
    expect(p.duration()).toBe(600);
    engines[0].events.ready();
    // The sound track used last time.
    expect(engines[0].audio).toBe('a2');
  });

  it.each([
    [{ subtitlesEnabledByDefault: true, preferredSubtitleLanguage: 'fr' }, 'sub_fr'],
    [{ subtitlesEnabledByDefault: true, preferredSubtitleLanguage: 'en' }, 'sub_en'],
    [{ subtitlesEnabledByDefault: true, preferHearingImpairedSubtitles: true }, 'sub_sdh'],
    [{ subtitlesEnabledByDefault: true, preferForcedSubtitles: true }, 'sub_signs'],
    // Forced subtitles go with the sound, which is Japanese here.
    [{ preferForcedSubtitles: true }, 'sub_ja_signs'],
    [{}, null],
  ])('puts on the subtitles that %o asks for', async (preferences, chosen) => {
    server.on('GET /v1/users/me', {
      body: { ...user(ALL_PERMISSIONS), preferences },
    });
    // Read them again, as they were read before the test began.
    const auth = TestBed.inject(Auth) as unknown as { loaded: { set(v: null): void } };
    auth.loaded.set(null);
    await TestBed.inject(Auth).loadUser();
    await player().play({ kind: 'movie', id: 'm_heat' });
    engines[0].subtitles = [
      { id: 'sub_signs', lang: 'en', label: 'English (Forced)', forced: true },
      { id: 'sub_en', lang: 'en', label: 'English' },
      { id: 'sub_sdh', lang: 'en', label: 'English (SDH)', hearingImpaired: true },
      { id: 'sub_fr', lang: 'fr', label: 'French' },
      { id: 'sub_ja_signs', lang: 'ja', label: 'Japanese (Forced)', forced: true },
    ];
    engines[0].events.ready();
    expect(engines[0].text).toBe(chosen);
  });

  it('starts from the start when asked', async () => {
    await player().play({ kind: 'movie', id: 'm_heat' }, { fromStart: true });
    expect(engines[0].start).toBe(0);
  });

  it('reports every ten seconds and on pause and seek', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    const p = await playing();
    expect(last(SESSION).body).toMatchObject({ state: 'PLAYING' });
    expect(server.called(STATE)).toHaveLength(0);

    media.currentTime = 131.7;
    vi.advanceTimersByTime(10_000);
    await settle();
    expect(last(STATE).query.get('updateMask')).toBe('position,audioLanguageCode');
    expect(last(STATE).body).toEqual({
      movieId: 'm_heat',
      position: '131s',
      audioLanguageCode: 'ja',
      playbackSessionId: 'ps_1',
    });

    await fire(p, 'seeked', { currentTime: 300 });
    expect(last(STATE).body).toMatchObject({ position: '300s' });

    await fire(p, 'pause', { paused: true, currentTime: 310 });
    expect(last(STATE).body).toMatchObject({ position: '310s' });
    expect(last(SESSION).body).toMatchObject({ state: 'PAUSED' });

    // Paused, it only says now and then that it is still there.
    const reports = server.called(STATE).length;
    vi.advanceTimersByTime(60_000);
    await settle();
    expect(server.called(STATE)).toHaveLength(reports);
    expect(last(SESSION).query.get('updateMask')).toBe('position');
  });

  it('ends the session where it got to', async () => {
    const p = await playing();
    media.currentTime = 200;
    await p.close();
    expect(last(STATE).body).toMatchObject({ position: '200s' });
    expect(last(SESSION).body).toMatchObject({ state: 'ENDED' });
    expect(engines[0].destroyed).toBe(true);
    expect(p.open()).toBe(false);
  });

  it('keeps the resume point if stopped before the picture moved', async () => {
    const p = player();
    await p.play({ kind: 'movie', id: 'm_heat' });
    await p.close();
    expect(server.called(STATE)).toHaveLength(0);
    expect(last(SESSION).body).toMatchObject({ state: 'ENDED' });
  });

  async function terminate(reason: string, message = '') {
    await settle();
    socket.onmessage!({
      data: JSON.stringify({
        sequence: '1',
        topic: 'users/u_1/playbackSessions',
        type: 'PLAYBACK_TERMINATED',
        resourceId: 'ps_1',
        payload: { terminationReason: reason, terminationMessage: message },
      }),
    });
    await settle();
  }

  it('says what an administrator said on stopping it', async () => {
    const p = await playing();
    const reports = server.called(STATE).length;
    await terminate('ADMIN_TERMINATED', 'Bedtime.');
    expect(p.problem()?.message).toBe('Stopped by an administrator. “Bedtime.”');
    expect(engines[0].destroyed).toBe(true);
    // Nothing more is said of a session that is over.
    expect(server.called(STATE)).toHaveLength(reports);
  });

  it('begins again, once, when a session has timed out', async () => {
    const p = await playing();
    media.currentTime = 250;
    await terminate('IDLE_TIMEOUT');
    expect(p.problem()).toBeNull();
    expect(engines).toHaveLength(2);
    expect(engines[1].start).toBe(250);
    await terminate('IDLE_TIMEOUT');
    expect(p.problem()?.message).toContain('idle');
  });

  it('names the devices in the way of a new stream', async () => {
    server.on('POST /v1/movies/m_heat:createPlaybackSession', {
      status: 429,
      body: {
        error: {
          code: 429,
          status: 'RESOURCE_EXHAUSTED',
          message: 'Stream limit reached (1 of 1).',
          details: [{ violations: [{ description: 'Playing on Living Room TV since 19:04 UTC' }] }],
        },
      },
    });
    const p = player();
    await p.play({ kind: 'movie', id: 'm_heat' });
    expect(p.problem()).toEqual({
      message: 'Stream limit reached (1 of 1).',
      details: ['Playing on Living Room TV since 19:04 UTC'],
      retry: true,
    });
  });

  it('explains a failure of the engine', async () => {
    server.on('GET /v1/playbackSessions/ps_1', { body: { id: 'ps_1', state: 'PLAYING' } });
    const p = await playing();
    engines[0].events.failed('other');
    await settle();
    // Survived: the picture was moving.
    expect(p.problem()).toBeNull();
    engines[0].events.failed('codec');
    await settle();
    expect(p.problem()?.message).toContain('cannot play the format');
    expect(p.problem()?.retry).toBe(false);
  });

  it('reports a title that is not there', async () => {
    server.on('GET /v1/movies/m_heat', {
      status: 404,
      body: error(404, 'NOT_FOUND', 'movie "m_heat" not found'),
    });
    const p = player();
    await p.play({ kind: 'movie', id: 'm_heat' });
    expect(p.problem()?.message).toContain('not found');
  });

  it('fills the window, shrinks to a bar and stops', async () => {
    server.on('GET /v1/users/me/watchStates', { body: {} });
    const harness = await RouterTestingHarness.create('/showcase');
    const page = harness.fixture.nativeElement as HTMLElement;
    const render = async () => {
      await settle();
      await harness.fixture.whenStable();
    };
    const p = player();
    const button = (name: string) =>
      page.querySelector<HTMLButtonElement>(`app-player button[aria-label="${name}"]`);
    await p.play({ kind: 'movie', id: 'm_heat' });
    await render();
    expect(page.querySelector('app-player h2, app-player p')?.textContent).toContain('Loading');
    expect(page.querySelector('app-player video')).toBe(p.video);
    expect(page.querySelector('#main')!.parentElement!.inert).toBeTruthy();

    button('Minimize player')!.click();
    await render();
    expect(button('Expand player')).not.toBeNull();
    expect(page.querySelector('app-player video')).toBe(p.video);
    expect(page.querySelector('#main')!.parentElement!.inert).toBeFalsy();

    button('Stop')!.click();
    await render();
    expect(page.querySelector('app-player')).toBeNull();
  });
});

describe('what a browser cannot play', () => {
  const playback = (video: string[], audio: string[]) =>
    ({
      videoRenditions: video.map((videoCodec) => ({ videoCodec })),
      audioRenditions: audio.map((codec) => ({ codec })),
    }) as never;
  const h264 = (mime: string) => mime.includes('avc1') || mime.includes('mp4a');

  it('is named', () => {
    expect(unsupported(playback(['hevc'], ['aac']), h264)).toContain('cannot play HEVC video');
    expect(unsupported(playback(['h264'], ['eac3']), h264)).toContain('Dolby Digital Plus audio');
    expect(unsupported(playback(['hevc', 'h264'], ['aac']), h264)).toBe('');
    // Not known here: the engine's to try.
    expect(unsupported(playback(['vvc'], []), h264)).toBe('');
  });
});
