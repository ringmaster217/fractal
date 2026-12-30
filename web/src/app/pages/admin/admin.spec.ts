import { TestBed } from '@angular/core/testing';
import { RouterTestingHarness } from '@angular/router/testing';

import { ALL_PERMISSIONS, FakeServer, user } from '../../../testing/server';
import { appConfig } from '../../app.config';
import { WEB_SOCKET } from '../../core/events';
import { Toasts } from '../../shared/toasts';
import { FakeSocket } from '../../../testing/socket';

const MOVIES = {
  id: 'movies',
  displayName: 'Movies',
  contentType: 'MOVIES',
  directories: ['/media/films'],
  enabled: true,
  scanState: 'IDLE',
  itemCount: 2,
  etag: 'e1',
};

const DISK = {
  id: 'disk',
  displayName: 'Disk',
  path: '/disk/out',
  enabled: true,
  state: 'OK',
  capacityBytes: '1000000000000',
  availableBytes: '600000000000',
  usedBytes: '100000000000',
  reservedBytes: '50000000000',
  pendingBytes: '20000000000',
  effectiveAvailableBytes: '530000000000',
  etag: 's1',
};

describe('libraries and storage', () => {
  let server: FakeServer;
  let sockets: FakeSocket[];

  beforeEach(() => {
    sockets = [];
    server = new FakeServer()
      .signedIn()
      .on('GET /v1/serverInfo', { body: { serverName: 'Den', version: '1' } })
      .on('GET /v1/users/me', { body: user(ALL_PERMISSIONS) })
      .on('POST /v1/events:createTicket', { body: { ticket: 'et_1' } })
      .on('GET /v1/libraries', { body: { libraries: [MOVIES] } })
      .on('GET /v1/storageLocations', { body: { storageLocations: [DISK] } });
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
    const text = (element: Element = document.body) => element.textContent!.replace(/\s+/g, ' ');
    const button = (name: string, within: Element = document.body) =>
      [...within.querySelectorAll('button')].find(
        (b) => (b.getAttribute('aria-label') ?? b.textContent!.trim()) === name,
      )!;
    const type = (selector: string, value: string) => {
      const input = document.querySelector<HTMLInputElement>(selector)!;
      input.value = value;
      input.dispatchEvent(new Event('input'));
    };
    return { page, settle, text, button, type };
  }

  it('shows a scan as it goes', async () => {
    const app = await open('/admin/libraries');
    expect(app.text(app.page)).toContain('/media/films');

    sockets[0].emit('libraries', 'RESOURCE_UPDATED', 'Library', 'movies', {
      ...MOVIES,
      scanState: 'SCANNING',
    });
    sockets[0].emit('libraries', 'SCAN_PROGRESS', 'Library', 'movies', {
      libraryId: 'movies',
      filesDiscovered: 40,
      filesProcessed: 10,
      itemsAdded: 3,
    });
    await app.settle();
    expect(app.text(app.page)).toContain('10 of 40 files · 3 added');
    expect(app.page.querySelector('[role=progressbar]')!.getAttribute('aria-valuenow')).toBe('25');

    sockets[0].emit('libraries', 'SCAN_PROGRESS', 'Library', 'movies', {
      libraryId: 'movies',
      filesDiscovered: 40,
      filesProcessed: 40,
      itemsAdded: 3,
      extractionVideosTotal: 8,
      extractionVideosProcessed: 2,
    });
    await app.settle();
    expect(app.text(app.page)).toContain('Extracting subtitles: 2 of 8 movies · 3 added');
    expect(app.page.querySelector('[role=progressbar]')!.getAttribute('aria-valuenow')).toBe('25');

    sockets[0].emit('libraries', 'RESOURCE_UPDATED', 'Library', 'movies', {
      ...MOVIES,
      itemCount: 5,
    });
    await app.settle();
    expect(app.page.querySelector('[role=progressbar]')).toBeNull();
    expect(app.text(app.page.querySelector('[data-testid=library]')!)).toContain('5');
  });

  it('shows how far the metadata lookup has got', async () => {
    const app = await open('/admin/libraries');
    const lookup = () => app.page.querySelector('[data-testid=lookup]');
    expect(lookup()).toBeNull();

    sockets[0].emit('libraries', 'RESOURCE_UPDATED', 'Library', 'movies', {
      ...MOVIES,
      itemCount: 8,
      metadataPendingCount: 6,
    });
    await app.settle();
    expect(app.text(lookup()!)).toContain('Looking up metadata: 2 of 8 movies');
    expect(app.page.querySelector('[role=progressbar]')!.getAttribute('aria-valuenow')).toBe('25');

    sockets[0].emit('libraries', 'RESOURCE_UPDATED', 'Library', 'movies', {
      ...MOVIES,
      itemCount: 8,
    });
    await app.settle();
    expect(lookup()).toBeNull();
  });

  it('starts a scan', async () => {
    server.on('POST /v1/libraries/movies:scan', {
      body: {
        id: 'op_1',
        metadata: {
          '@type': 'type.googleapis.com/fractal.v1.ScanLibraryMetadata',
          libraryId: 'movies',
        },
      },
    });
    const app = await open('/admin/libraries');
    app.button('Actions for Movies').click();
    await app.settle();
    [...document.querySelectorAll<HTMLElement>('[role=menuitem]')]
      .find((item) => item.textContent!.trim() === 'Scan now')!
      .click();
    await app.settle();
    expect(server.called('POST /v1/libraries/movies:scan')).toHaveLength(1);
    expect(TestBed.inject(Toasts).list()).toEqual([]);
  });

  it('adds a library that is enabled', async () => {
    server.on('POST /v1/libraries', { body: { ...MOVIES, id: 'tv' } });
    server.on('GET /v1/filesystem:validate', { body: { exists: true, suitability: 'OK' } });
    const app = await open('/admin/libraries');
    app.button('Add library').click();
    await app.settle();
    app.type('app-library-dialog input[name=id]', 'tv');
    app.type('app-library-dialog input[name=displayName]', 'Shows');
    app.type('app-library-dialog app-path-picker input', '/media/tv');
    await app.settle(450);
    app.button('Add').click();
    await app.settle();
    const [made] = server.called('POST /v1/libraries');
    expect(made.query.get('id')).toBe('tv');
    expect(made.body).toMatchObject({
      displayName: 'Shows',
      contentType: 'MOVIES',
      directories: ['/media/tv'],
      enabled: true,
    });
  });

  it('will not add storage inside a library, and says why', async () => {
    server.on('GET /v1/filesystem:validate', {
      body: {
        exists: true,
        suitability: 'ERROR',
        issues: [
          {
            code: 'NESTED_UNDER_LIBRARY',
            severity: 'ERROR',
            message: 'the path is a library directory or is inside one',
          },
        ],
      },
    });
    const app = await open('/admin/storage');
    app.button('Add location').click();
    await app.settle();
    app.type('app-storage-dialog app-path-picker input', '/media/films/out');
    await app.settle(450);
    expect(app.text()).toContain('the path is a library directory or is inside one');
    expect(app.text()).toContain('This folder cannot be used for transcodes.');
    expect(app.button('Add').disabled).toBe(true);
  });

  it('shows what takes the disk, reserved and pending among it', async () => {
    const app = await open('/admin/storage');
    const shown = app.text(app.page.querySelector('app-capacity-bar')!);
    expect(shown).toContain('Other files300.0 GB');
    expect(shown).toContain('Transcodes100.0 GB');
    expect(shown).toContain('Reserved50.0 GB');
    expect(shown).toContain('Pending jobs20.0 GB');
    expect(shown).toContain('Free530.0 GB');
  });

  it('changes only what was changed of a location', async () => {
    server.on('PATCH /v1/storageLocations/disk', { body: DISK });
    server.on('GET /v1/storageLocations/disk', { body: DISK });
    const app = await open('/admin/storage/disk');
    app.button('Edit').click();
    await app.settle();
    app.type('app-storage-dialog input[name=reserved]', '80 GB');
    app.button('Save').click();
    await app.settle();
    const [patch] = server.called('PATCH /v1/storageLocations/disk');
    expect(patch.query.get('updateMask')).toBe('reservedBytes');
    expect(patch.body).toMatchObject({ reservedBytes: '80000000000', etag: 's1' });
  });
});
