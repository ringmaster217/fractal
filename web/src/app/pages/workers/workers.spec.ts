import { TestBed } from '@angular/core/testing';
import { RouterTestingHarness } from '@angular/router/testing';

import { ALL_PERMISSIONS, error, FakeServer, user } from '../../../testing/server';
import { appConfig } from '../../app.config';
import { WEB_SOCKET } from '../../core/events';
import { Toasts } from '../../shared/toasts';
import { readLabels } from './worker-data';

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

const WORKER = {
  id: 'tower',
  displayName: 'Tower',
  workerClass: 'PERSISTENT',
  state: 'IDLE',
  enabled: true,
  maxConcurrentTasks: 2,
  labels: { site: 'attic' },
  etag: 'e1',
};

describe('workers', () => {
  let server: FakeServer;
  let sockets: FakeSocket[];

  beforeEach(() => {
    sockets = [];
    server = new FakeServer()
      .signedIn()
      .on('GET /v1/serverInfo', { body: { serverName: 'Den', version: '1' } })
      .on('GET /v1/users/me', { body: user(ALL_PERMISSIONS) })
      .on('POST /v1/events:createTicket', { body: { ticket: 'et_1' } })
      .on('GET /v1/workers', { body: { workers: [WORKER] } })
      .on('GET /v1/workers/tower', { body: WORKER })
      .on('GET /v1/workers/tower/leases', { body: { leases: [] } });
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
    const type = (name: string, value: string) => {
      const input = document.querySelector<HTMLInputElement>(`[name=${name}]`)!;
      input.value = value;
      input.dispatchEvent(new Event('input'));
    };
    return { page, settle, text, button, type };
  }

  it('adds a worker, shows its token once and sees it connect', async () => {
    server.on('POST /v1/workers', (call) =>
      call.query.get('id') === 'mini'
        ? { body: { worker: { id: 'mini' }, registrationToken: 'wrt_secret' } }
        : { status: 400, body: error(400, 'INVALID_ARGUMENT', 'bad id', 'id') },
    );
    const app = await open('/jobs/workers');
    expect(app.text(app.page)).toContain('1 online · 0 offline');

    app.button('Add worker').click();
    await app.settle();
    app.type('id', 'mini');
    app.type('labels', 'no equals');
    app.button('Add').click();
    await app.settle();
    expect(app.text()).toContain('Each line must be key=value.');
    expect(server.called('POST /v1/workers')).toHaveLength(0);

    app.type('labels', 'site=attic');
    app.button('Add').click();
    await app.settle();
    expect(server.called('POST /v1/workers')[0].body).toMatchObject({
      workerClass: 'PERSISTENT',
      labels: { site: 'attic' },
    });
    const command = [...document.querySelectorAll('textarea')].at(-1)!.value;
    expect(command).toContain("FRACTAL_TOKEN='wrt_secret' fractal worker --server '");
    const connection = () => app.text(document.querySelector('[data-testid=connection]')!);
    expect(connection()).toContain('Waiting');

    sockets[0].emit('workers/mini', 'RESOURCE_UPDATED', 'Worker', 'mini', {
      id: 'mini',
      state: 'IDLE',
    });
    await app.settle();
    expect(connection()).toContain('has connected');
    app.button('Done').click();
  });

  it('saves only what was changed of a worker', async () => {
    server.on('PATCH /v1/workers/tower', { body: { ...WORKER, maxConcurrentTasks: 4 } });
    const app = await open('/jobs/workers/tower');
    expect(app.button('Save').disabled).toBe(true);
    app.type('maxConcurrentTasks', '4');
    await app.settle();
    app.button('Save').click();
    await app.settle();
    const [patch] = server.called('PATCH /v1/workers/tower');
    expect(patch.query.get('updateMask')).toBe('maxConcurrentTasks');
    expect(patch.body).toMatchObject({ maxConcurrentTasks: 4, etag: 'e1' });
    expect(
      TestBed.inject(Toasts)
        .list()
        .map((t) => t.message),
    ).toContain('Saved.');
  });

  it('forces the deletion of a connected worker, and only drains on request', async () => {
    server
      .on('POST /v1/workers/tower:drain', { body: { ...WORKER, state: 'DRAINING' } })
      .on('DELETE /v1/workers/tower', { body: {} });
    const app = await open('/jobs/workers/tower');
    app.button('Drain').click();
    await app.settle();
    expect(server.called('POST /v1/workers/tower:drain')).toHaveLength(1);

    app.button('Delete').click();
    await app.settle();
    const dialog = document.querySelector('app-confirm-dialog')!;
    expect(app.text(dialog)).toContain('goes back in the queue');
    app.button('Delete', dialog).click();
    await app.settle();
    expect(server.called('DELETE /v1/workers/tower')[0].query.get('force')).toBe('true');
  });

  it('adds a pool and shows its enrollment token', async () => {
    server
      .on('GET /v1/workerPools', { body: { workerPools: [] } })
      .on('POST /v1/workerPools', { body: { id: 'k8s', enrollmentToken: 'wet_secret' } });
    const app = await open('/jobs/pools');
    expect(app.text(app.page)).toContain('No pool yet.');
    app.button('Add pool').click();
    await app.settle();
    app.type('id', 'k8s');
    app.type('displayName', 'Cluster');
    app.type('registrationTtl', 'soon');
    app.button('Add').click();
    await app.settle();
    expect(app.text()).toContain('Write a time such as 90s or 5m.');

    app.type('registrationTtl', '5m');
    app.button('Add').click();
    await app.settle();
    const [made] = server.called('POST /v1/workerPools');
    expect(made.query.get('id')).toBe('k8s');
    expect(made.body).toMatchObject({ displayName: 'Cluster', registrationTtl: '300s' });
    expect([...document.querySelectorAll('textarea')].at(-1)!.value).toContain('wet_secret');
    app.button('Done').click();
  });

  it('marks what no connected worker can do', async () => {
    server.on('GET /v1/transcodeCapabilities', {
      body: {
        offlineWorkerCount: 1,
        videoEncoders: [
          { name: 'libx264', availability: 'ONLINE' },
          { name: 'h264_nvenc', availability: 'STALE', lastSeenTime: '2026-12-01T10:00:00Z' },
        ],
        accelerators: [
          {
            backend: 'NVENC',
            name: 'RTX 4070',
            availability: 'STALE',
            offlineWorkerIds: ['tower'],
          },
        ],
      },
    });
    const app = await open('/jobs/capabilities');
    const items = [...app.page.querySelectorAll('[data-testid=capability]')].map((e) =>
      app.text(e),
    );
    expect(items[0]).not.toContain('STALE');
    expect(items[1]).toContain('STALE');
    expect(items[1]).toContain('last seen Dec 1, 2026');
    expect(app.text(app.page.querySelector('[data-testid=accelerator]')!)).toContain(
      'tower (offline)',
    );
  });

  it('reads labels', () => {
    expect(readLabels('a=1\n\n b = two=2 ')).toEqual({ a: '1', b: 'two=2' });
    expect(readLabels('=1')).toBeNull();
  });
});
