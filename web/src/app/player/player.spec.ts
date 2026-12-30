import { TestBed } from '@angular/core/testing';
import { RouterTestingHarness } from '@angular/router/testing';

import { ALL_PERMISSIONS, error, FakeServer, user } from '../../testing/server';
import { appConfig } from '../app.config';
import { Auth } from '../core/auth/auth';
import { device } from '../core/auth/device';
import { WEB_SOCKET } from '../core/events';
import { type Engine, type EngineEvents, PLAYER_ENGINE, type Track } from './engine';
import { thumbnailAt } from './extras';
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

  it('tries subtitles out without moving where the viewer had got to', async () => {
    const p = player();
    await p.tryOut({ kind: 'movie', id: 'm_heat' }, 42, 'sub_fr');
    expect(engines[0].start).toBe(42);
    expect(p.heading().subtitle).toBe('Trying out · 1995');
    engines[0].subtitles = [
      { id: 'sub_en', lang: 'en', label: 'English' },
      { id: 'sub_fr', lang: 'fr', label: 'French' },
    ];
    engines[0].events.ready();
    expect(engines[0].text).toBe('sub_fr');

    await fire(p, 'playing', { paused: false, currentTime: 50 });
    await fire(p, 'seeked', { currentTime: 90 });
    expect(last(SESSION).body).toEqual({ position: '90s' });
    await p.close();
    expect(server.called(STATE)).toHaveLength(0);

    // Playing it afterwards is watching again, from the saved place.
    await p.play({ kind: 'movie', id: 'm_heat' });
    expect(engines[1].start).toBe(120);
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

  const socketSays = async (event: object) => {
    await settle();
    socket.onmessage!({ data: JSON.stringify({ sequence: '1', ...event }) });
    await settle();
  };

  it('offers to skip only inside a part that is marked', async () => {
    server
      .on('GET /v1/movies/m_heat', {
        body: {
          ...MOVIE,
          source: {
            ...MOVIE.source,
            chapters: [
              { index: 0, startTime: '0s', endTime: '200s', title: 'Start' },
              { index: 1, startTime: '200s', endTime: '600s', title: 'Vault' },
            ],
          },
          playback: { ...MOVIE.playback, markerCount: 2 },
        },
      })
      .on('GET /v1/movies/m_heat/markers', {
        body: {
          markers: [
            { id: 'mk_1', type: 'INTRO', startTime: '130s', endTime: '160s', enabled: true },
            { id: 'mk_2', type: 'RECAP', startTime: '300s', endTime: '330s', enabled: false },
          ],
        },
      });
    const p = await playing();
    expect(p.chapters()).toEqual([
      { start: 0, title: 'Start' },
      { start: 200, title: 'Vault' },
    ]);
    for (const [at, offered] of [
      [129, false],
      [130, true],
      [159, true],
      [160, false],
      // Not one that has been turned off.
      [310, false],
    ] as const) {
      await fire(p, 'timeupdate', { currentTime: at });
      expect(!!p.skippable(), `at ${at}`).toBe(offered);
    }
    await fire(p, 'timeupdate', { currentTime: 140 });
    p.skipPart();
    expect(media.currentTime).toBe(160);
    expect(p.skippable()).toBeUndefined();
  });

  it('asks for nothing that a title does not have', async () => {
    const p = await playing();
    expect(p.chapters()).toEqual([]);
    expect(p.thumbnails()).toBeNull();
    expect(p.skippable()).toBeUndefined();
    expect(p.upNext()).toBeNull();
    expect(server.calls.filter((c) => /markers|trickplay|episodes/.test(c.path))).toEqual([]);
  });

  it('plays on when the extras cannot be read', async () => {
    server.on('GET /v1/movies/m_heat', {
      body: {
        ...MOVIE,
        playback: {
          ...MOVIE.playback,
          markerCount: 1,
          trickplay: { sets: [{ width: 320, indexPath: '/nothing' }] },
        },
      },
    });
    const p = await playing();
    expect(p.problem()).toBeNull();
    expect(p.playing()).toBe(true);
    expect(p.skippable()).toBeUndefined();
  });

  it('finds the thumbnail of a moment', async () => {
    const path = '/v1/movies/m_heat/trickplay/320';
    server
      .on('GET /v1/movies/m_heat', {
        body: {
          ...MOVIE,
          playback: {
            ...MOVIE.playback,
            trickplay: {
              sets: [
                { width: 640, indexPath: '/v1/movies/m_heat/trickplay/640/index.json' },
                { width: 320, indexPath: `${path}/index.json` },
              ],
            },
          },
        },
      })
      .on(`GET ${path}/index.json`, {
        body: {
          width: 320,
          height: 180,
          interval: '10s',
          columns: 2,
          rows: 2,
          thumbnailCount: 6,
          sheets: ['sheet-0.jpg?v=2&token=dt_1', 'sheet-1.jpg?v=2&token=dt_1'],
        },
      });
    const p = await playing();
    expect(last(`GET ${path}/index.json`).query.get('token')).toBe('dt_1');
    const thumbnails = p.thumbnails()!;
    expect(thumbnailAt(thumbnails, 35)).toEqual({
      width: 192,
      height: 108,
      image: `url("${path}/sheet-0.jpg?v=2&token=dt_1")`,
      size: '384px 216px',
      offset: '-192px -108px',
    });
    // Past the last, the last.
    expect(thumbnailAt(thumbnails, 600)).toMatchObject({
      image: `url("${path}/sheet-1.jpg?v=2&token=dt_1")`,
      offset: '-192px 0px',
    });
  });

  describe('at the end of an episode', () => {
    const episode = (id: string, season: number, number: number) => ({
      id,
      tvShowId: 'tv_1',
      seasonNumber: season,
      episodeNumber: number,
      title: `Title ${id}`,
      source: { duration: '600s', audio: [{}] },
      playback: { state: 'READY', videoRenditions: [{}], audioRenditions: [{}] },
    });
    const NEXT_SEASON = 'GET /v1/tvShows/tv_1/seasons/2/episodes';
    const STATE_1 = 'PATCH /v1/users/me/watchStates/ep_1';

    beforeEach(() => {
      const first = episode('ep_1', 1, 8);
      server
        .on('GET /v1/episodes/ep_1', {
          body: { ...first, playback: { ...first.playback, markerCount: 1 } },
        })
        .on('GET /v1/episodes/ep_1/markers', {
          body: {
            markers: [
              { id: 'mk_1', type: 'CREDITS', startTime: '560s', endTime: '600s', enabled: true },
            ],
          },
        })
        .on('GET /v1/episodes/ep_2', { body: episode('ep_2', 2, 1) })
        .on('GET /v1/tvShows/tv_1', { body: { title: 'Severance' } })
        .on('GET /v1/tvShows/tv_1/seasons/1/episodes', { body: {} })
        .on('GET /v1/tvShows/tv_1/seasons', {
          body: { seasons: [{ seasonNumber: 0 }, { seasonNumber: 1 }, { seasonNumber: 2 }] },
        })
        .on(NEXT_SEASON, { body: { episodes: [episode('ep_2', 2, 1)] } })
        .on('POST /v1/episodes/ep_1:createPlaybackSession', {
          body: { session: { id: 'ps_1' }, manifestUrl: '/manifest.mpd?token=dt_1' },
        })
        .on('POST /v1/episodes/ep_2:createPlaybackSession', {
          body: { session: { id: 'ps_2' }, manifestUrl: '/manifest.mpd?token=dt_2' },
        })
        .on(STATE_1, { body: {} })
        .on('PATCH /v1/users/me/watchStates/ep_2', { body: {} })
        .on('PATCH /v1/playbackSessions/ps_2', { body: {} });
    });

    async function watching(autoPlayNextEpisode: boolean) {
      server.on('GET /v1/users/me', {
        body: { ...user(ALL_PERMISSIONS), preferences: { autoPlayNextEpisode } },
      });
      const auth = TestBed.inject(Auth) as unknown as { loaded: { set(v: null): void } };
      auth.loaded.set(null);
      await TestBed.inject(Auth).loadUser();
      const p = player();
      await p.play({ kind: 'episode', id: 'ep_1' });
      engines[0].events.ready();
      await fire(p, 'playing', { paused: false, currentTime: 100 });
      return p;
    }

    const tick = async (ms: number) => {
      TestBed.tick();
      vi.advanceTimersByTime(ms);
      await settle();
      TestBed.tick();
    };

    it('counts down to the next from the credits', async () => {
      vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
      const p = await watching(true);
      expect(p.upNext()).toBeNull();
      await fire(p, 'timeupdate', { currentTime: 565 });
      expect(p.upNext()).toEqual({ id: 'ep_2', title: 'Title ep_2', subtitle: 'S02E01' });
      await tick(3000);
      expect(p.countdown()).toBe(7);
      // It waits while the episode does.
      await fire(p, 'pause', { paused: true });
      await tick(5000);
      expect(p.countdown()).toBe(7);
      await fire(p, 'play', { paused: false });
      await tick(7000);
      expect(p.target()).toEqual({ kind: 'episode', id: 'ep_2' });
      expect(engines).toHaveLength(2);
      // The one left behind counts as seen.
      expect(last(STATE_1).body).toMatchObject({ position: '600s' });
      expect(last(SESSION).body).toMatchObject({ state: 'ENDED' });
    });

    it('stays when told to', async () => {
      vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
      const p = await watching(true);
      await fire(p, 'timeupdate', { currentTime: 565 });
      p.declineNext();
      await tick(20_000);
      expect(p.upNext()).toBeNull();
      expect(p.target()).toEqual({ kind: 'episode', id: 'ep_1' });
      // With the card gone the credits can still be skipped.
      expect(p.skippable()).toBeDefined();
      await fire(p, 'ended', { ended: true, paused: true });
      expect(p.open()).toBe(false);
    });

    it('waits to be asked where that is preferred', async () => {
      vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
      const p = await watching(false);
      await fire(p, 'ended', { ended: true, paused: true, currentTime: 600 });
      await tick(30_000);
      expect(p.upNext()?.id).toBe('ep_2');
      expect(p.countdown()).toBeNull();
      expect(p.target()).toEqual({ kind: 'episode', id: 'ep_1' });
      await p.playNext();
      expect(p.target()).toEqual({ kind: 'episode', id: 'ep_2' });
    });

    it('goes straight on from the bar along the foot', async () => {
      const p = await watching(true);
      p.mode.set('mini');
      await fire(p, 'ended', { ended: true, paused: true, currentTime: 600 });
      expect(p.target()).toEqual({ kind: 'episode', id: 'ep_2' });
      expect(p.mode()).toBe('mini');
    });

    it('closes after the last of a series', async () => {
      server.on(NEXT_SEASON, { body: {} });
      const p = await watching(true);
      await fire(p, 'ended', { ended: true, paused: true, currentTime: 600 });
      expect(p.open()).toBe(false);
    });
  });

  describe('while paused', () => {
    const moved = (position: string, lastDeviceId = 'phone') =>
      socketSays({
        topic: 'users/u_1/watchStates',
        type: 'RESOURCE_UPDATED',
        resourceType: 'WatchState',
        resourceId: 'm_heat',
        payload: { id: 'm_heat', movieId: 'm_heat', position, lastDeviceId },
      });

    it('goes where another device has got to, and leaves that saved', async () => {
      const p = await playing();
      await fire(p, 'pause', { paused: true, currentTime: 121 });
      const reports = server.called(STATE).length;
      await moved('400s');
      expect(media.currentTime).toBe(400);
      expect(p.position()).toBe(400);
      await fire(p, 'seeked');
      await p.close();
      expect(server.called(STATE)).toHaveLength(reports);
    });

    it('reports again once it is played here', async () => {
      const p = await playing();
      await fire(p, 'pause', { paused: true, currentTime: 121 });
      await moved('400s');
      await fire(p, 'play', { paused: false });
      await fire(p, 'seeked', { currentTime: 405 });
      expect(last(STATE).body).toMatchObject({ position: '405s' });
    });

    it('takes no notice of itself', async () => {
      const p = await playing();
      await fire(p, 'pause', { paused: true, currentTime: 121 });
      await moved('400s', device(server.storage).deviceId);
      expect(media.currentTime).toBe(121);
    });

    it('is not moved while playing', async () => {
      await playing();
      await moved('400s');
      expect(media.currentTime).toBe(121);
    });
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
