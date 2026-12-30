import { Location } from '@angular/common';
import { TestBed } from '@angular/core/testing';
import { Router } from '@angular/router';
import { RouterTestingHarness } from '@angular/router/testing';

import { ALL_PERMISSIONS, FakeServer, user } from '../../../testing/server';
import { appConfig } from '../../app.config';
import { WEB_SOCKET } from '../../core/events';

class FakeSocket {
  readyState: number = WebSocket.OPEN;
  onopen?: () => void;
  onmessage?: (message: { data: string }) => void;
  onclose?: () => void;
  private sequence = 0;

  send(): void {
    // Subscriptions need no answer here.
  }

  close(): void {
    this.readyState = WebSocket.CLOSED;
  }

  emit(topic: string, type: string, resourceType: string, resourceId: string, payload: unknown) {
    const sequence = String(++this.sequence);
    this.onmessage?.({
      data: JSON.stringify({ sequence, topic, type, resourceType, resourceId, payload }),
    });
  }
}

const HEAT = {
  id: 'm_heat',
  title: 'Heat',
  releaseDate: { year: 1995, month: 12, day: 15 },
  source: { video: { width: 3840, height: 1600, dynamicRange: 'HDR10' } },
  playback: { state: 'NOT_TRANSCODED' },
  userState: { movieId: 'm_heat', percentComplete: 40 },
};

describe('the library', () => {
  let server: FakeServer;
  let sockets: FakeSocket[];

  beforeEach(() => {
    sockets = [];
    server = new FakeServer()
      .signedIn()
      .on('GET /v1/serverInfo', { body: { serverName: 'Den', version: '1' } })
      .on('GET /v1/users/me', { body: user(ALL_PERMISSIONS) })
      .on('POST /v1/events:createTicket', { body: { ticket: 'et_1' } })
      .on('GET /v1/movies', { body: { movies: [HEAT], totalSize: 1 } })
      .on('GET /v1/tvShows', { body: { tvShows: [], totalSize: 0 } })
      .on('GET /v1/users/me/watchStates', { body: { watchStates: [], totalSize: 0 } })
      .on('GET /v1/users/me/continueWatching', { body: { items: [] } });
    TestBed.configureTestingModule({
      providers: [
        ...appConfig.providers,
        server.providers(),
        {
          provide: WEB_SOCKET,
          useValue: () => {
            const socket = new FakeSocket();
            sockets.push(socket);
            setTimeout(() => socket.onopen?.());
            return socket as unknown as WebSocket;
          },
        },
      ],
    });
  });

  async function open(path: string) {
    const harness = await RouterTestingHarness.create(path);
    const page = harness.fixture.nativeElement as HTMLElement;
    const settle = async (ms = 0) => {
      for (let i = 0; i < 4; i++) {
        await new Promise((resolve) => setTimeout(resolve, i ? 20 : ms));
        await harness.fixture.whenStable();
      }
    };
    await settle();
    const cards = () => [...page.querySelectorAll('app-poster-card')];
    const text = () => page.textContent!.replace(/\s+/g, ' ');
    return { harness, page, settle, cards, text, router: TestBed.inject(Router) };
  }

  const listed = () =>
    server.called('GET /v1/movies').filter((call) => call.query.get('pageSize') === '100');

  it('asks for what the URL says, and a change of filter changes the URL', async () => {
    const app = await open('/movies/unwatched?year=1995&genre=Crime&sort=releaseDate+desc');
    const query = listed().at(-1)!.query;
    expect(query.get('filter')).toBe(
      'userState.played = false AND releaseDate >= "1995-01-01" AND ' +
        'releaseDate <= "1995-12-31" AND genres:"Crime"',
    );
    expect(query.get('orderBy')).toBe('releaseDate desc');
    expect(app.page.querySelector<HTMLInputElement>('[name=year]')!.value).toBe('1995');
    expect(app.text()).toContain('1 movie');

    const hdr = app.page.querySelector<HTMLSelectElement>('[name=hdr]')!;
    hdr.value = 'HDR10';
    hdr.dispatchEvent(new Event('change'));
    await app.settle();
    expect(app.router.url).toContain('hdr=HDR10');
    expect(listed().at(-1)!.query.get('filter')).toContain('playback.dynamicRanges:HDR10');
  });

  it('shows what a title is and where watching got to', async () => {
    const app = await open('/movies');
    const [card] = app.cards();
    expect(card.textContent).toContain('4K HDR');
    expect(card.textContent).toContain('NOT TRANSCODED');
    expect(card.textContent).toContain('1995');
    expect(card.querySelector('[role=progressbar]')?.getAttribute('aria-valuenow')).toBe('40');
    expect(card.querySelector('a')?.getAttribute('href')).toBe('/movies/m_heat');
  });

  it('updates a card when the server says it changed, keeping the watch state', async () => {
    const app = await open('/movies');
    await app.settle();
    const changed = { ...HEAT, playback: { state: 'READY' }, userState: undefined };
    sockets[0].emit('catalog/movies', 'RESOURCE_UPDATED', 'Movie', 'm_heat', changed);
    await app.settle();
    expect(app.cards()[0].textContent).not.toContain('NOT TRANSCODED');
    expect(app.cards()[0].querySelector('[role=progressbar]')).not.toBeNull();

    sockets[0].emit('users/u_1/watchStates', 'RESOURCE_UPDATED', 'WatchState', 'm_heat', {
      id: 'm_heat',
      movieId: 'm_heat',
      played: true,
    });
    await app.settle();
    expect(app.cards()[0].textContent).toContain('Watched');

    sockets[0].emit('catalog/movies', 'RESOURCE_DELETED', 'Movie', 'm_heat', { id: 'm_heat' });
    await app.settle();
    expect(app.cards()).toHaveLength(0);
    expect(app.text()).toContain('0 movies');
    expect(app.text()).toContain('Nothing here yet.');
  });

  it('keeps the list when going back to it', async () => {
    const app = await open('/movies');
    app.router.setUpLocationChangeListener();
    await app.router.navigateByUrl('/movies/m_heat');
    await app.settle();
    // Nothing more comes from the server: what was read has to do.
    server.on('GET /v1/movies', () => new Promise(() => undefined));
    TestBed.inject(Location).back();
    await app.settle();
    expect(app.router.url).toBe('/movies');
    expect(app.cards()).toHaveLength(1);
  });

  it('says so when the list cannot be read, and tries again', async () => {
    server.on('GET /v1/movies', { status: 500, body: { error: { message: 'disk on fire' } } });
    const app = await open('/movies');
    expect(app.page.querySelector('[role=alert]')?.textContent).toContain('disk on fire');
    server.on('GET /v1/movies', { body: { movies: [HEAT], totalSize: 1 } });
    [...app.page.querySelectorAll<HTMLButtonElement>('button')]
      .find((b) => b.textContent?.includes('Try again'))!
      .click();
    await app.settle();
    expect(app.cards()).toHaveLength(1);
  });

  it('shows home only what the user may see', async () => {
    server.on('GET /v1/users/me', { body: user(['LIBRARY_READ']) });
    const app = await open('/');
    expect(app.text()).toContain('Recently Added Movies');
    expect(app.text()).not.toContain('Active Streams');
    expect(app.text()).not.toContain('Jobs Running');
    expect(app.text()).not.toContain('Active Jobs');
    expect(server.called('GET /v1/transcodeJobs')).toHaveLength(0);
    expect(server.called('GET /v1/settings')).toHaveLength(0);
    expect(server.called('GET /v1/playbackSessions')).toHaveLength(0);
  });
});
