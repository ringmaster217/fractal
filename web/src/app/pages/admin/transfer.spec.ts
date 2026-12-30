import { TestBed } from '@angular/core/testing';
import { RouterTestingHarness } from '@angular/router/testing';

import { ALL_PERMISSIONS, FakeServer, user } from '../../../testing/server';
import { appConfig } from '../../app.config';

const operation = (type: string, response: object) => ({
  body: {
    id: 'op_1',
    done: true,
    response: { '@type': `type.googleapis.com/fractal.v1.${type}`, ...response },
  },
});

const REPORT = {
  id: 'im_1',
  state: 'SUCCEEDED',
  validateOnly: true,
  matchedCount: 3,
  unmatchedCount: 1,
  unmatchedSamples: ['Lost Film (1990)'],
  recordCounts: { watchStates: '4' },
  users: [{ archiveUserId: 'u_old', username: 'rose', outcome: 'UNMATCHED' }],
};

describe('health, export and import', () => {
  let server: FakeServer;

  beforeEach(() => {
    server = new FakeServer()
      .signedIn()
      .on('GET /v1/serverInfo', { body: { serverName: 'Den', version: '1' } })
      .on('GET /v1/users/me', { body: user(ALL_PERMISSIONS) })
      .on('GET /v1/users', { body: { users: [{ id: 'u_2', username: 'rosie' }] } })
      .on('GET /v1/exports', { body: {} })
      .on('GET /v1/imports', { body: {} })
      .on('GET /v1/health', {
        body: {
          status: 'DEGRADED',
          databaseLatency: '0.002s',
          onlineWorkerCount: 2,
          checks: [{ name: 'storage:disk', status: 'DEGRADED', availableBytes: '5000000000' }],
          queueDepths: [{ type: 'RENDITION', schedulingReason: 'WORKERS_BUSY', taskCount: 3 }],
        },
      });
    TestBed.configureTestingModule({ providers: [...appConfig.providers, server.providers()] });
  });

  async function open(path: string) {
    const harness = await RouterTestingHarness.create(path);
    const page = harness.fixture.nativeElement as HTMLElement;
    const settle = async () => {
      for (let i = 0; i < 4; i++) {
        await new Promise((resolve) => setTimeout(resolve, i ? 10 : 0));
        await harness.fixture.whenStable();
      }
    };
    await settle();
    const text = () => document.body.textContent!.replace(/\s+/g, ' ');
    const button = (name: string) =>
      [...document.body.querySelectorAll('button')].find((b) => b.textContent!.trim() === name)!;
    const click = async (name: string) => {
      button(name).click();
      await settle();
    };
    const fill = async (selector: string, value: string, event = 'input') => {
      const input = document.querySelector<HTMLInputElement>(selector)!;
      input.value = value;
      input.dispatchEvent(new Event(event));
      await settle();
    };
    return { page, settle, text, button, click, fill };
  }

  it('shows the health of each part and the queue', async () => {
    const app = await open('/admin/health');
    expect(app.text()).toContain('Storage disk');
    expect(app.text()).toContain('5.0 GB');
    expect(app.text()).toContain('2.0 ms');
    expect(app.text()).toContain('WORKERS BUSY');
    expect(app.text()).toContain('Video');
  });

  it('makes an export and lists it', async () => {
    server.on('POST /v1/exports', operation('Export', { id: 'ex_1', state: 'SUCCEEDED' }));
    const app = await open('/admin/export');
    expect(app.text()).toContain('No export yet.');
    await app.click('New export');
    server.on('GET /v1/exports', {
      body: {
        exports: [{ id: 'ex_1', state: 'SUCCEEDED', scopes: ['USERS'], sizeBytes: '2000' }],
      },
    });
    await app.click('Export');
    const [made] = server.called('POST /v1/exports');
    expect((made.body as { scopes: string[] }).scopes).toHaveLength(11);
    expect(made.body).not.toHaveProperty('includeCredentials');
    expect(app.text()).toContain('2.0 kB');
    expect(app.button('Download')).toBeDefined();
  });

  it('checks before it imports, and again after anything changes', async () => {
    server.on('POST /v1/imports', operation('Import', REPORT));
    const app = await open('/admin/export');
    expect(app.button('Import')).toBeUndefined();

    await app.fill('input[name=location]', '/backup/old box.tar.zst');
    await app.click('Check archive');
    const [check] = server.called('POST /v1/imports');
    expect(check.body).toEqual({
      sourceUri: 'file:///backup/old%20box.tar.zst',
      mode: 'MERGE',
      validateOnly: true,
    });
    expect(app.text()).toContain('Lost Film (1990)');
    expect(app.text()).toContain('Titles found here: 3.');
    expect(app.button('Import').disabled).toBe(false);

    await app.fill('select[aria-label="Who rose is here"]', 'u_2', 'change');
    expect(app.button('Import').disabled).toBe(true);
    await app.click('Check archive');
    expect(server.called('POST /v1/imports')[1].body).toMatchObject({
      userIdMapping: { u_old: 'u_2' },
      validateOnly: true,
    });
    expect(app.button('Import').disabled).toBe(false);
  });

  it('replaces only once confirmed', async () => {
    server.on('POST /v1/imports', operation('Import', REPORT));
    const app = await open('/admin/export');
    await app.fill('input[name=location]', '/backup/a.tar.zst');
    await app.fill('select[name=mode]', '2', 'change');
    await app.click('Check archive');
    await app.click('Import');
    expect(app.text()).toContain('the archive wins');
    await app.click('Cancel');
    expect(server.called('POST /v1/imports')).toHaveLength(1);

    await app.click('Import');
    await app.click('Replace');
    const run = server.called('POST /v1/imports')[1].body as Record<string, unknown>;
    expect(run['mode']).toBe('REPLACE');
    expect(run['validateOnly']).toBeUndefined();
    expect(app.text()).toContain('Imported.');
  });

  it('keeps health to those who manage the server', async () => {
    server.on('GET /v1/users/me', { body: user(['LIBRARY_READ']) });
    server.on('GET /v1/movies', { body: {} });
    const app = await open('/movies');
    expect(app.page.querySelector('app-health-dot')).toBeNull();
    expect(server.called('GET /v1/health')).toHaveLength(0);
  });
});
