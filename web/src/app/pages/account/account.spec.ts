import { TestBed } from '@angular/core/testing';
import { Router } from '@angular/router';
import { RouterTestingHarness } from '@angular/router/testing';

import { ALL_PERMISSIONS, error, FakeServer, user } from '../../../testing/server';
import { FakeSocket } from '../../../testing/socket';
import { appConfig } from '../../app.config';
import { WEB_SOCKET } from '../../core/events';
import { Notices } from '../../shell/notices';

const ME = {
  ...user(ALL_PERMISSIONS),
  etag: 'u1',
  preferences: {
    interfaceLanguage: 'en',
    preferredAudioLanguage: 'ja',
    maxStreamingBitrateBps: '8000000',
    resumeThresholdPercent: 2,
    playedThresholdPercent: 90,
  },
};

const SESSIONS = [
  { id: 's_1', deviceName: 'This browser', isCurrent: true, createTime: '2026-01-01T10:00:00Z' },
  { id: 's_2', deviceName: 'Phone', createTime: '2026-01-02T10:00:00Z' },
];

describe('the account', () => {
  let server: FakeServer;
  let sockets: FakeSocket[];

  beforeEach(() => {
    sockets = [];
    server = new FakeServer()
      .signedIn()
      .on('GET /v1/serverInfo', { body: { serverName: 'Den', version: '1.2' } })
      .on('GET /v1/users/me', { body: ME })
      .on('POST /v1/events:createTicket', { body: { ticket: 'et_1' } })
      .on('GET /v1/workers', {
        body: { workers: [{ id: 'w_1', displayName: 'attic', state: 'OFFLINE' }] },
      })
      .on('GET /v1/users/me/sessions', { body: { sessions: SESSIONS } })
      .on('GET /v1/playbackSessions', { body: {} });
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

  afterEach(() => document.querySelector('.cdk-overlay-container')?.replaceChildren());

  async function open(path: string) {
    const harness = await RouterTestingHarness.create(path);
    const settle = async () => {
      for (let i = 0; i < 4; i++) {
        await new Promise((resolve) => setTimeout(resolve, i ? 20 : 0));
        await harness.fixture.whenStable();
      }
    };
    await settle();
    const text = () => document.body.textContent!.replace(/\s+/g, ' ');
    const button = (name: string) =>
      [...document.body.querySelectorAll<HTMLElement>('button, a')].find(
        (b) => (b.getAttribute('aria-label') ?? b.textContent!.trim()) === name,
      )!;
    const click = async (name: string) => {
      button(name).click();
      await settle();
    };
    const page = harness.fixture.nativeElement as HTMLElement;
    return { page, settle, text, button, click };
  }

  it('saves every preference but the interface language, which it keeps', async () => {
    server.on('PATCH /v1/users/me', { body: ME });
    const app = await open('/account?tab=preferences');
    const input = (name: string) => app.page.querySelector<HTMLInputElement>(`[name=${name}]`)!;
    expect(input('preferredAudioLanguage').value).toBe('ja');
    input('preferredSubtitleLanguage').value = 'fr';
    for (const name of [
      'subtitlesEnabledByDefault',
      'preferHearingImpairedSubtitles',
      'preferForcedSubtitles',
      'autoPlayNextEpisode',
    ]) {
      input(name).checked = true;
    }
    input('playedThresholdPercent').value = '85';
    await app.click('Save');

    const [call] = server.called('PATCH /v1/users/me');
    expect(call.query.get('updateMask')).toBe('preferences');
    expect(call.body).toEqual({
      etag: 'u1',
      preferences: {
        interfaceLanguage: 'en',
        preferredAudioLanguage: 'ja',
        preferredSubtitleLanguage: 'fr',
        subtitlesEnabledByDefault: true,
        preferHearingImpairedSubtitles: true,
        preferForcedSubtitles: true,
        maxStreamingBitrateBps: '8000000',
        resumeThresholdPercent: 2,
        playedThresholdPercent: 85,
        autoPlayNextEpisode: true,
      },
    });
  });

  it('saves only the names that changed and says what is wrong with them', async () => {
    server.on('PATCH /v1/users/me', {
      status: 400,
      body: error(400, 'INVALID_ARGUMENT', 'not an email address', 'email'),
    });
    const app = await open('/account');
    app.page.querySelector<HTMLInputElement>('[name=email]')!.value = 'a@b';
    await app.click('Save');
    expect(server.called('PATCH /v1/users/me')[0].query.get('updateMask')).toBe('email');
    expect(app.text()).toContain('not an email address');
  });

  it('lists the devices and signs another one out once sure', async () => {
    server.on('DELETE /v1/users/me/sessions/s_2', { body: {} });
    const app = await open('/account?tab=devices');
    expect(app.text()).toContain('This browser This device');
    expect(server.called('GET /v1/playbackSessions')[0].query.get('filter')).toContain(
      'userId = "u_1" AND (state = STARTING',
    );
    await app.click('Sign out Phone');
    expect(server.called('DELETE /v1/users/me/sessions/s_2')).toHaveLength(0);
    server.on('GET /v1/users/me/sessions', { body: { sessions: [SESSIONS[0]] } });
    [...document.querySelectorAll<HTMLElement>('app-confirm-dialog button')].at(-1)!.click();
    await app.settle();
    expect(server.called('DELETE /v1/users/me/sessions/s_2')).toHaveLength(1);
    expect(app.text()).not.toContain('Phone');
  });

  it('exports one’s own data and offers it for download', async () => {
    server.on('POST /v1/users/me:exportData', {
      body: {
        id: 'op_1',
        done: true,
        response: {
          '@type': 'type.googleapis.com/fractal.v1.Export',
          id: 'ex_1',
          state: 'SUCCEEDED',
          sizeBytes: '2048',
        },
      },
    });
    const app = await open('/account?tab=data');
    await app.click('Export my data');
    expect(app.text()).toContain('Download (2.0 kB)');
  });

  it('says which version this is and credits TMDB', async () => {
    const app = await open('/account?tab=about');
    expect(app.text()).toContain('Version 1.2');
    expect(app.text()).toContain('not endorsed or certified by TMDB');
  });

  it('collects what goes wrong while it is open, once each', async () => {
    const app = await open('/account?tab=about');
    const notices = TestBed.inject(Notices);
    expect(notices.list().map((n) => n.title)).toEqual(['A worker is offline: attic']);

    const soon = new Date(Date.now() + 60_000).toISOString();
    const job = {
      id: 'j_1',
      movieId: 'm_1',
      sourceSummary: { title: 'Heat' },
      state: 'FAILED',
      endTime: soon,
      error: { message: 'no encoder' },
    };
    const socket = sockets.at(-1)!;
    socket.emit('transcodeJobs', 'RESOURCE_UPDATED', 'TranscodeJob', 'j_1', job);
    socket.emit('transcodeJobs', 'RESOURCE_UPDATED', 'TranscodeJob', 'j_1', job);
    socket.emit('transcodeJobs', 'RESOURCE_UPDATED', 'TranscodeJob', 'j_0', {
      ...job,
      id: 'j_0',
      endTime: '2020-01-01T00:00:00Z',
    });
    socket.emit('libraries', 'RESOURCE_UPDATED', 'Library', 'films', {
      id: 'films',
      displayName: 'Films',
      lastScanTime: soon,
      lastScanError: { message: 'the folder is gone' },
    });
    socket.emit('workers', 'RESOURCE_UPDATED', 'Worker', 'w_1', {
      id: 'w_1',
      displayName: 'attic',
      state: 'OFFLINE',
    });
    await app.settle();
    expect(notices.list().map((n) => n.title)).toEqual([
      'A scan failed: Films',
      'A job failed: Heat',
      'A worker is offline: attic',
    ]);

    await app.click('Notifications, 3 new');
    expect(app.text()).toContain('no encoder');
    expect(notices.unread()).toBe(0);
    await app.click('Clear');
    expect(notices.list()).toEqual([]);
  });

  it('tells of a new version that waits for someone', async () => {
    server.on('GET /v1/softwareUpdate', {
      body: { latestVersion: 'v1.3.0', state: 'AVAILABLE', blocker: 'CONTAINER' },
    });
    await open('/account?tab=about');
    const [notice] = TestBed.inject(Notices)
      .list()
      .filter((n) => n.title.includes('v1.3.0'));
    expect(notice.title).toBe('Fractal v1.3.0 is available');
    expect(notice.detail).toContain('pull the new image');
  });

  it('has no bell for those who could be told of nothing', async () => {
    server.on('GET /v1/users/me', { body: user(['LIBRARY_READ']) });
    const app = await open('/account');
    expect(app.button('Notifications')).toBeUndefined();
    expect(server.called('GET /v1/workers')).toHaveLength(0);
    expect(TestBed.inject(Router).url).toBe('/account');
  });
});
