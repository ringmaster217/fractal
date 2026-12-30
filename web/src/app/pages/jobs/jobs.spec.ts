import { TestBed } from '@angular/core/testing';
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

const JOB = {
  id: 'j_1',
  movieId: 'm_heat',
  sourceSummary: { title: 'Heat', sourceSizeBytes: '1000' },
  state: 'RUNNING',
  priority: 0,
  progressPercent: 10,
  taskCount: 2,
  pinnedWorkerId: 'w_1',
  pinnedWorkerOnline: true,
  createTime: '2026-12-01T10:00:00Z',
};

const TASKS = [
  {
    id: 't_1',
    jobId: 'j_1',
    type: 'RENDITION',
    profileDisplayName: '720p',
    state: 'RUNNING',
    progress: { percent: 20 },
    attemptCount: 1,
    maxAttempts: 3,
    logPath: '/v1/transcodeJobs/j_1/tasks/t_1/log',
  },
  {
    id: 't_2',
    jobId: 'j_1',
    type: 'TRANSCRIPTION',
    state: 'QUEUED',
    schedulingReason: 'NO_MATCHING_WORKER',
    maxAttempts: 3,
  },
];

describe('jobs', () => {
  let server: FakeServer;
  let sockets: FakeSocket[];

  beforeEach(() => {
    sockets = [];
    server = new FakeServer()
      .signedIn()
      .on('GET /v1/serverInfo', { body: { serverName: 'Den', version: '1' } })
      .on('GET /v1/users/me', { body: user(ALL_PERMISSIONS) })
      .on('POST /v1/events:createTicket', { body: { ticket: 'et_1' } })
      .on('GET /v1/transcodeJobs', { body: { transcodeJobs: [JOB], totalSize: 1 } })
      .on('GET /v1/transcodeJobs/j_1', { body: JOB })
      .on('GET /v1/transcodeJobs/j_1/tasks', { body: { tasks: TASKS } })
      .on('GET /v1/workers', { body: { workers: [{ id: 'w_1', displayName: 'Tower' }] } })
      .on('GET /v1/transcodeProfiles', {
        body: { transcodeProfiles: [{ id: '720p', displayName: '720p', enabled: true }] },
      })
      .on('GET /v1/libraries', { body: { libraries: [] } });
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
    const text = (element: Element = page) => element.textContent!.replace(/\s+/g, ' ');
    const button = (name: string, within: Element = document.body) =>
      [...within.querySelectorAll('button')].find(
        (b) => (b.getAttribute('aria-label') ?? b.textContent!.trim()) === name,
      )!;
    const choose = (selector: string, value?: string) => {
      const input = document.querySelector<HTMLInputElement>(selector)!;
      if (value === undefined) {
        input.click();
        return;
      }
      input.value = value;
      input.dispatchEvent(new Event(input.tagName === 'SELECT' ? 'change' : 'input'));
    };
    return { page, settle, text, button, choose };
  }

  it('lists the running jobs, opens one to its tasks and follows them', async () => {
    const app = await open('/jobs');
    expect(
      server
        .called('GET /v1/transcodeJobs')
        .some((c) => c.query.get('filter') === 'state = RUNNING'),
    ).toBe(true);
    expect(app.text()).toContain('Heat');
    expect(app.text()).toContain('Tower');

    app.button('Tasks of Heat').click();
    await app.settle();
    expect(app.text()).toContain('Video: 720p');
    expect(app.text()).toContain('No connected worker can run this.');

    const asked = server.calls.length;
    sockets[0].emit('transcodeJobs/j_1', 'PROGRESS', 'TranscodeTask', 't_1', {
      jobId: 'j_1',
      taskId: 't_1',
      taskType: 'RENDITION',
      state: 'RUNNING',
      progress: { percent: 80, speedFactor: 2 },
      jobProgressPercent: 40,
    });
    await app.settle();
    const bar = (name: string) =>
      app.page.querySelector(`[aria-label="Progress of ${name}"]`)?.getAttribute('aria-valuenow');
    expect(bar('Heat')).toBe('40');
    expect(bar('Video: 720p')).toBe('80');
    expect(app.text()).toContain('2.0×');
    expect(server.calls.length).toBe(asked);

    sockets[0].emit('transcodeJobs/j_1', 'RESOURCE_UPDATED', 'TranscodeJob', 'j_1', {
      ...JOB,
      state: 'SUCCEEDED',
    });
    await app.settle();
    expect(app.text()).toContain('Nothing is being transcoded.');
  });

  it('shows a job with why its tasks wait, and a log', async () => {
    server.on('GET /v1/transcodeJobs/j_1/tasks/t_1/log', { body: 'frame=10' });
    const app = await open('/jobs/j_1');
    expect(app.text()).toContain('Heat');
    expect(app.text()).toContain('No connected worker can run this.');
    expect(app.text()).not.toContain('Retry');
    app.button('Log').click();
    await app.settle();
    expect(document.querySelector('app-log-dialog pre')!.textContent).toContain('frame=10');
  });

  it('says when a job is gone', async () => {
    const app = await open('/jobs/j_nope');
    expect(app.text()).toContain('There is no such job.');
  });

  it('previews a new job before queuing it', async () => {
    server
      .on('GET /v1:search', {
        body: { results: [{ type: 'MOVIE', movie: { id: 'm_heat', title: 'Heat' } }] },
      })
      .on('POST /v1/movies/m_heat:transcode', {
        body: { ...JOB, taskCount: 3, skippedTaskCount: 1, estimatedOutputBytes: '2000000000' },
      });
    const app = await open('/jobs/history');
    app.button('New job').click();
    await app.settle();
    expect(app.button('Queue').disabled).toBe(true);
    app.choose('input[name=search]', 'hea');
    await app.settle(250);
    app.button('Heat', document.querySelector('app-new-job-dialog')!).click();
    await app.settle(250);
    const preview = () => app.text(document.querySelector('[data-testid=preview]')!);
    expect(preview()).toContain('2 tasks would be queued, and 1 skipped, about 2');
    const calls = () => server.called('POST /v1/movies/m_heat:transcode');
    expect(calls().at(-1)!.body).toMatchObject({ validateOnly: true });
    app.button('Queue').click();
    await app.settle();
    expect(calls().at(-1)!.body).not.toHaveProperty('validateOnly');
  });

  it('says why nothing can be queued', async () => {
    server.on('POST /v1/movies:transcode', {
      status: 400,
      body: { error: { code: 400, status: 'FAILED_PRECONDITION', message: 'no storage location' } },
    });
    const app = await open('/jobs/queued');
    app.button('New job').click();
    await app.settle();
    app.choose('input[name=kind][value=movies]');
    await app.settle(250);
    expect(app.text(document.querySelector('[data-testid=preview]')!)).toContain(
      'no storage location',
    );
    expect(app.button('Queue').disabled).toBe(true);
  });

  it('counts what a purge would remove before it does', async () => {
    server.on('POST /v1/transcodeJobs:purge', { body: { purgedCount: 3 } });
    const app = await open('/jobs/history');
    app.button('Purge…').click();
    await app.settle();
    expect(app.text(document.querySelector('[data-testid=purge-count]')!)).toContain(
      '3 jobs match',
    );
    app.choose('input[name=days]', '30');
    await app.settle();
    const bodies = () => server.called('POST /v1/transcodeJobs:purge').map((c) => c.body);
    expect((bodies().at(-1) as { filter: string }).filter).toContain('endTime < "');
    app.button('Purge').click();
    await app.settle();
    expect(bodies().at(-1)).not.toHaveProperty('validateOnly');
  });
});
