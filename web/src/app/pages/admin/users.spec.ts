import { TestBed } from '@angular/core/testing';
import { RouterTestingHarness } from '@angular/router/testing';

import { ALL_PERMISSIONS, FakeServer, user } from '../../../testing/server';
import { FakeSocket } from '../../../testing/socket';
import { appConfig } from '../../app.config';
import { WEB_SOCKET } from '../../core/events';

const ROSE = {
  id: 'u_rose',
  username: 'rose',
  displayName: 'Rose',
  role: 'MEMBER',
  enabled: true,
  permissionOverrides: [],
  etag: 'r1',
};

const SESSION = {
  id: 'ps_1',
  userId: 'u_rose',
  movieId: 'm_1',
  itemSummary: { title: 'Heat' },
  state: 'PLAYING',
  deviceName: 'Kitchen TV',
  position: '60s',
  duration: '600s',
  startTime: '2026-01-01T10:00:00Z',
};

describe('users, keys and streams', () => {
  let server: FakeServer;
  let sockets: FakeSocket[];

  beforeEach(() => {
    sockets = [];
    server = new FakeServer()
      .signedIn()
      .on('GET /v1/serverInfo', { body: { serverName: 'Den', version: '1' } })
      .on('GET /v1/users/me', { body: user(ALL_PERMISSIONS) })
      .on('POST /v1/events:createTicket', { body: { ticket: 'et_1' } })
      .on('GET /v1/users', { body: { users: [ROSE] } })
      .on('GET /v1/users/u_rose', { body: ROSE })
      .on('GET /v1/libraries', {
        body: { libraries: [{ id: 'movies', displayName: 'Movies' }] },
      });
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
    const settle = async () => {
      for (let i = 0; i < 4; i++) {
        await new Promise((resolve) => setTimeout(resolve, i ? 20 : 0));
        await harness.fixture.whenStable();
      }
    };
    await settle();
    const text = () => document.body.textContent!.replace(/\s+/g, ' ');
    const button = (name: string) =>
      [...document.body.querySelectorAll('button')].find(
        (b) => (b.getAttribute('aria-label') ?? b.textContent!.trim()) === name,
      )!;
    const fill = (selector: string, value: string, event = 'input') => {
      const input = document.querySelector<HTMLInputElement>(selector)!;
      input.value = value;
      input.dispatchEvent(new Event(event));
    };
    return { page, settle, text, button, fill };
  }

  it('adds a user with a first password', async () => {
    server.on('POST /v1/users', { body: ROSE });
    const app = await open('/admin/users');
    app.button('Add user').click();
    await app.settle();
    app.fill('app-add-user-dialog input[name=username]', 'rose');
    app.fill('app-add-user-dialog input[name=password]', 'a long password');
    app.button('Add').click();
    await app.settle();
    const [made] = server.called('POST /v1/users');
    expect(made.body).toMatchObject({
      username: 'rose',
      password: 'a long password',
      role: 'MEMBER',
    });
  });

  it('saves only what was changed of a user', async () => {
    server.on('PATCH /v1/users/u_rose', { body: { ...ROSE, etag: 'r2' } });
    const app = await open('/admin/users/u_rose');
    expect(app.button('Save').disabled).toBe(true);

    app.fill('select[aria-label="Server manage"]', '+', 'change');
    app.fill('select[name=streams]', 'unlimited', 'change');
    app.button('Only some libraries').click();
    await app.settle();
    expect(app.text()).toContain('Choose at least one library.');
    document.querySelector<HTMLInputElement>('input[type=checkbox][value=movies]')!.click();
    await app.settle();
    app.button('Save').click();
    await app.settle();

    const [patch] = server.called('PATCH /v1/users/u_rose');
    expect(patch.query.get('updateMask')).toBe(
      'permissionOverrides,libraryIds,maxConcurrentStreams',
    );
    expect(patch.body).toMatchObject({
      permissionOverrides: ['+SERVER_MANAGE'],
      libraryIds: ['movies'],
      maxConcurrentStreams: -1,
      etag: 'r1',
    });
  });

  it('offers to reload a user changed meanwhile', async () => {
    server.on('PATCH /v1/users/u_rose', {
      status: 409,
      body: { error: { code: 409, status: 'ABORTED', message: 'stale' } },
    });
    const app = await open('/admin/users/u_rose');
    app.fill('input[name=displayName]', 'Rosie');
    await app.settle();
    app.button('Save').click();
    await app.settle();
    expect(app.text()).toContain('This user was changed meanwhile.');
    app.button('Reload').click();
    await app.settle();
    expect(document.querySelector<HTMLInputElement>('input[name=displayName]')!.value).toBe('Rose');
  });

  it('shows the secret of a new key once, to be copied', async () => {
    server.on('GET /v1/users/u_1/apiKeys', { body: {} }).on('POST /v1/users/me/apiKeys', {
      body: { id: 'ak_1', displayName: 'Backup', secret: 'frk_secret' },
    });
    const app = await open('/admin/api-keys');
    app.button('New API key').click();
    await app.settle();
    app.fill('app-api-key-dialog input[name=displayName]', 'Backup');
    app.button('Create').click();
    await app.settle();
    expect(document.querySelector<HTMLTextAreaElement>('app-copy-field textarea')!.value).toBe(
      'frk_secret',
    );
    expect(app.button('Copy Secret')).toBeDefined();

    app.button('Done').click();
    await app.settle();
    expect(document.querySelector('app-api-key-dialog')).toBeNull();
    expect(document.body.innerHTML).not.toContain('frk_secret');
  });

  it('lists another user’s keys without offering to make one', async () => {
    server.on('GET /v1/users/u_rose/apiKeys', {
      body: { apiKeys: [{ id: 'ak_2', displayName: 'Script', prefix: 'frk_abcdefgh' }] },
    });
    const app = await open('/admin/api-keys?user=u_rose');
    expect(app.text()).toContain('Script');
    expect(app.button('New API key')).toBeUndefined();
  });

  it('takes a stopped stream off the list at once', async () => {
    server
      .on('GET /v1/playbackSessions', { body: { playbackSessions: [SESSION] } })
      .on('POST /v1/playbackSessions/ps_1:terminate', {
        body: { ...SESSION, state: 'TERMINATED' },
      });
    const app = await open('/admin/streams');
    expect(app.text()).toContain('Kitchen TV');

    app.button('Stop the stream of Rose').click();
    await app.settle();
    app.fill('app-stop-dialog input[name=message]', 'Bed time');
    app.button('Stop stream').click();
    await app.settle();
    const [stopped] = server.called('POST /v1/playbackSessions/ps_1:terminate');
    expect(stopped.body).toEqual({ message: 'Bed time' });
    expect(app.text()).toContain('Nothing is playing.');
  });

  it('follows streams as they start and are stopped elsewhere', async () => {
    server.on('GET /v1/playbackSessions', { body: {} });
    const app = await open('/admin/streams');
    expect(app.text()).toContain('Nothing is playing.');

    sockets[0].emit('playbackSessions', 'RESOURCE_CREATED', 'PlaybackSession', 'ps_1', SESSION);
    await app.settle();
    expect(app.text()).toContain('Heat');

    sockets[0].emit('playbackSessions', 'PLAYBACK_TERMINATED', 'PlaybackSession', 'ps_1', {
      terminationReason: 'ADMIN_TERMINATED',
    });
    await app.settle();
    expect(app.text()).toContain('Nothing is playing.');
  });
});
