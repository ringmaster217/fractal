import { TestBed } from '@angular/core/testing';
import { Router } from '@angular/router';
import { RouterTestingHarness } from '@angular/router/testing';
import { create } from '@bufbuild/protobuf';
import {
  AudioRenditionSchema,
  MediaSourceSchema,
  PlaybackInfo_State,
  PlaybackInfoSchema,
  VideoRenditionSchema,
} from '@gen/fractal/v1/media_pb';

import { ALL_PERMISSIONS, error, FakeServer, user } from '../../../testing/server';
import { appConfig } from '../../app.config';
import { WEB_SOCKET } from '../../core/events';
import { CONFLICT } from './edit-dialog';
import { update, wholeNumber } from './fields';
import { playability } from './playability';
import { Toasts } from '../../shared/toasts';

const MOVIE = {
  id: 'm_heat',
  title: 'Heat',
  overview: 'A heist.',
  genres: ['Crime'],
  etag: 'v1',
  releaseDate: { year: 1995, month: 12, day: 15 },
  source: { filePath: '/media/heat.mkv', sizeBytes: '48200000000', duration: '10200s' },
  playback: { state: 'NOT_TRANSCODED' },
  cast: [{ creditId: 'c1', personId: 'p_al', name: 'Al Pacino', character: 'Hanna' }],
  userState: { movieId: 'm_heat' },
};

const SHOW = {
  id: 'tv_w',
  title: 'The Wire',
  seasonCount: 2,
  episodeCount: 2,
  userState: { unwatchedEpisodeCount: 1, nextUpEpisodeId: 'e_2', nextUpSeasonNumber: 2 },
};

describe('a title’s page', () => {
  let server: FakeServer;

  beforeEach(() => {
    server = new FakeServer()
      .signedIn()
      .on('GET /v1/serverInfo', { body: { serverName: 'Den', version: '1' } })
      .on('GET /v1/users/me', { body: user(ALL_PERMISSIONS) })
      .on('GET /v1/movies/m_heat', { body: MOVIE })
      .on('GET /v1/transcodeJobs', {
        body: {
          transcodeJobs: [{ id: 'j_1', state: 'FAILED', error: { message: 'encoder exploded' } }],
        },
      });
    TestBed.configureTestingModule({
      providers: [
        ...appConfig.providers,
        server.providers(),
        // Events play no part here.
        {
          provide: WEB_SOCKET,
          useValue: () => ({ close: () => undefined, send: () => undefined }),
        },
      ],
    });
  });

  afterEach(() => document.querySelector('.cdk-overlay-container')?.replaceChildren());

  async function open(path: string) {
    const harness = await RouterTestingHarness.create(path);
    const page = harness.fixture.nativeElement as HTMLElement;
    const settle = async () => {
      for (let i = 0; i < 4; i++) {
        await new Promise((resolve) => setTimeout(resolve));
        await harness.fixture.whenStable();
      }
    };
    await settle();
    // Dialogs and menus are in an overlay, outside the page.
    const buttons = () => [...document.body.querySelectorAll('button')];
    const button = (name: string) =>
      buttons().find(
        (b) => (b.getAttribute('aria-label') ?? b.textContent)!.trim() === name,
      ) as HTMLButtonElement;
    const click = async (name: string) => {
      button(name).click();
      await settle();
    };
    const text = () => page.textContent!.replace(/\s+/g, ' ');
    return { page, settle, button, click, text, router: TestBed.inject(Router) };
  }

  it('says what there is and why it cannot be played', async () => {
    const app = await open('/movies/m_heat');
    expect(app.page.querySelector('h1')?.textContent).toContain('Heat');
    expect(app.text()).toContain('1995 · 2h 50m');
    expect(app.text()).toContain('/media/heat.mkv');
    expect(app.text()).toContain('it has not been transcoded');
    expect(app.text()).toContain('Last job: failed — encoder exploded');
    expect(app.page.querySelector('a[href="/movies?genre=Crime"]')).not.toBeNull();
    expect(app.page.querySelector('a[href="/people/p_al"]')?.textContent).toContain('Al Pacino');
    expect(document.title).toBe('Heat · Fractal');
  });

  it('offers a member nothing that changes the title', async () => {
    server.on('GET /v1/users/me', { body: user(['LIBRARY_READ']) });
    const app = await open('/movies/m_heat');
    expect(app.button('Favorite')).toBeDefined();
    expect(app.button('Watched')).toBeDefined();
    expect(app.button('Transcode')).toBeUndefined();
    expect(app.button('More actions')).toBeUndefined();
    expect(app.button('Delete')).toBeUndefined();
    expect(server.called('GET /v1/transcodeJobs')).toHaveLength(0);
  });

  it('marks a favorite and reads the title again', async () => {
    server.on('PATCH /v1/users/me/watchStates/m_heat', { body: { id: 'm_heat' } });
    const app = await open('/movies/m_heat');
    server.on('GET /v1/movies/m_heat', {
      body: { ...MOVIE, userState: { movieId: 'm_heat', favorite: true } },
    });
    await app.click('Favorite');
    const [call] = server.called('PATCH /v1/users/me/watchStates/m_heat');
    expect(call.query.get('updateMask')).toBe('favorite');
    expect(call.query.get('allowMissing')).toBe('true');
    expect(call.body).toEqual({ movieId: 'm_heat', favorite: true });
    expect(app.button('Favorite').getAttribute('aria-pressed')).toBe('true');
  });

  it('refreshes metadata, reading what the operation carries', async () => {
    server.on('POST /v1/movies/m_heat:refreshMetadata', {
      body: {
        id: 'op_1',
        done: true,
        metadata: {
          '@type': 'type.googleapis.com/fractal.v1.RefreshMetadataMetadata',
          itemId: 'm_heat',
        },
        response: { '@type': 'type.googleapis.com/fractal.v1.Movie', id: 'm_heat' },
      },
    });
    const app = await open('/movies/m_heat');
    await app.click('More actions');
    await app.click('Refresh metadata');
    expect(
      TestBed.inject(Toasts)
        .list()
        .map((t) => t.message),
    ).toContain('Metadata refreshed.');
  });

  it('saves only what was edited, and says so when it was stale', async () => {
    server.on('PATCH /v1/movies/m_heat', {
      status: 409,
      body: error(409, 'ABORTED', 'etag does not match'),
    });
    const app = await open('/movies/m_heat');
    await app.click('More actions');
    await app.click('Edit metadata');
    const dialog = document.querySelector('[role=dialog]')!;
    const title = dialog.querySelector<HTMLInputElement>('[name=title]')!;
    expect(title.value).toBe('Heat');
    title.value = 'Heat!';
    title.dispatchEvent(new Event('input'));
    await app.click('Save');

    const [call] = server.called('PATCH /v1/movies/m_heat');
    expect(call.query.get('updateMask')).toBe('title');
    expect(call.body).toMatchObject({ title: 'Heat!', etag: 'v1' });
    expect(dialog.querySelector('[role=alert]')?.textContent).toContain(CONFLICT);

    server.on('PATCH /v1/movies/m_heat', { body: { ...MOVIE, title: 'Heat!', etag: 'v2' } });
    server.on('GET /v1/movies/m_heat', { body: { ...MOVIE, title: 'Heat!', etag: 'v2' } });
    await app.click('Save');
    expect(document.querySelector('[role=dialog]')).toBeNull();
    expect(app.page.querySelector('h1')?.textContent).toContain('Heat!');
  });

  it('deletes only once confirmed, then returns to the list', async () => {
    server
      .on('DELETE /v1/movies/m_heat', { body: {} })
      .on('GET /v1/movies', { body: { movies: [] } })
      .on('GET /v1/users/me/watchStates', { body: {} });
    const app = await open('/movies/m_heat');
    await app.click('More actions');
    await app.click('Delete');
    expect(document.querySelector('[role=dialog]')?.textContent).toContain('source files stay');
    await app.click('Cancel');
    expect(server.called('DELETE /v1/movies/m_heat')).toHaveLength(0);

    await app.click('More actions');
    await app.click('Delete');
    [...document.querySelectorAll<HTMLButtonElement>('[role=dialog] button')]
      .find((b) => b.textContent?.trim() === 'Delete')!
      .click();
    await app.settle();
    expect(server.called('DELETE /v1/movies/m_heat')[0].query.get('etag')).toBe('v1');
    expect(app.router.url).toBe('/movies');
  });

  it('says when the title is gone', async () => {
    const app = await open('/movies/m_none');
    expect(app.text()).toContain('no longer in your library');
  });

  it('opens a show at the season to watch next', async () => {
    server
      .on('GET /v1/tvShows/tv_w', { body: SHOW })
      .on('GET /v1/tvShows/tv_w/seasons', {
        body: {
          seasons: [
            { seasonNumber: 1, userState: {} },
            { seasonNumber: 2, userState: { unwatchedEpisodeCount: 1 } },
          ],
        },
      })
      .on('GET /v1/tvShows/tv_w/seasons/2/episodes', {
        body: {
          episodes: [
            { id: 'e_2', tvShowId: 'tv_w', seasonNumber: 2, episodeNumber: 1, title: 'Ebb Tide' },
          ],
        },
      })
      .on('GET /v1/tvShows/tv_w/seasons/1/episodes', { body: { episodes: [] } })
      .on('POST /v1/users/me/watchStates:markPlayed', { body: { markedCount: 1 } });
    const app = await open('/tv/tv_w');
    expect(app.text()).toContain('S02E01');
    expect(app.text()).toContain('Ebb Tide');
    await app.click('Mark season watched');
    expect(server.called('POST /v1/users/me/watchStates:markPlayed')[0].body).toEqual({
      tvShowId: 'tv_w',
      seasonNumber: 2,
    });

    const select = app.page.querySelector('select')!;
    select.value = '1';
    select.dispatchEvent(new Event('change'));
    await app.settle();
    expect(app.router.url).toBe('/tv/tv_w?season=1');
    expect(server.called('GET /v1/tvShows/tv_w/seasons/1/episodes')).not.toHaveLength(0);
  });

  it('gathers what a person did in each title', async () => {
    server
      .on('GET /v1/people/p_al', { body: { id: 'p_al', name: 'Al Pacino' } })
      .on('GET /v1/people/p_al/credits', {
        body: {
          credits: [
            { creditId: 'c1', creditType: 'CAST', character: 'Hanna', movie: MOVIE },
            { creditId: 'c2', creditType: 'CREW', job: 'Producer', movie: MOVIE },
          ],
        },
      });
    const app = await open('/people/p_al');
    expect(app.page.querySelectorAll('app-poster-card')).toHaveLength(1);
    expect(app.text()).toContain('as Hanna, Producer');
  });
});

describe('playability', () => {
  const info = (state: PlaybackInfo_State, video: boolean, audio: boolean) =>
    create(PlaybackInfoSchema, {
      state,
      videoRenditions: video ? [create(VideoRenditionSchema)] : [],
      audioRenditions: audio ? [create(AudioRenditionSchema)] : [],
    });
  const source = create(MediaSourceSchema, { audio: [{}] });
  const { NOT_TRANSCODED, TRANSCODING, PARTIAL, READY, STALE } = PlaybackInfo_State;

  it('needs a picture, and sound where the source has any', () => {
    expect(playability(source, info(READY, true, true))).toEqual({ playable: true, note: '' });
    expect(playability(source, info(STALE, true, true)).playable).toBe(true);
    expect(playability(source, info(PARTIAL, true, false)).note).toContain('no sound track');
    expect(playability(source, info(PARTIAL, false, true)).note).toContain('no picture');
    expect(playability(create(MediaSourceSchema), info(READY, true, false)).playable).toBe(true);
    expect(playability(source, info(TRANSCODING, false, false)).note).toContain('Being transcoded');
    expect(playability(source, info(NOT_TRANSCODED, false, false)).playable).toBe(false);
  });
});

describe('editing fields', () => {
  it('sends what changed, converted, with the lock', () => {
    expect(update({ title: 'A', runtime: '90' }, true, { runtime: wholeNumber })).toEqual({
      value: { title: 'A', runtime: 90, metadataLocked: true },
      mask: ['title', 'runtime', 'metadataLocked'],
    });
    // Left to the server to refuse by name.
    expect(wholeNumber('ninety')).toBe(-1);
  });
});
