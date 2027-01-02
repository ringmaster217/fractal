import { TestBed } from '@angular/core/testing';
import { RouterTestingHarness } from '@angular/router/testing';

import { ALL_PERMISSIONS, error, FakeServer, user } from '../../../testing/server';
import { appConfig } from '../../app.config';

const NVENC = {
  id: 'uhd',
  displayName: '4K HEVC',
  kind: 'VIDEO',
  enabled: true,
  renditionCount: 12,
  etag: 'e1',
  dynamicRangeHandling: 'PRESERVE',
  packaging: {},
  video: {
    codec: 'HEVC',
    encoder: 'hevc_nvenc',
    width: 3840,
    height: 2160,
    bitrateBps: '20000000',
    maxBitrateBps: '30000000',
    crf: 18,
    preset: 'slow',
  },
};

const CAPABILITIES = {
  videoEncoders: [
    { name: 'libx264', availability: 'ONLINE' },
    { name: 'libx265', availability: 'ONLINE' },
    { name: 'hevc_nvenc', availability: 'STALE' },
  ],
  audioEncoders: [{ name: 'aac', availability: 'ONLINE' }],
};

describe('transcode profiles', () => {
  let server: FakeServer;
  let permissions: string[];

  beforeEach(() => {
    permissions = ALL_PERMISSIONS;
    server = new FakeServer()
      .signedIn()
      .on('GET /v1/serverInfo', { body: { serverName: 'Den', version: '1' } })
      .on('GET /v1/users/me', () => ({ body: user(permissions) }))
      .on('GET /v1/transcodeCapabilities', { body: CAPABILITIES })
      .on('GET /v1/transcodeProfiles', { body: { transcodeProfiles: [NVENC] } })
      .on('GET /v1/transcodeProfiles/uhd', { body: NVENC });
    TestBed.configureTestingModule({ providers: [...appConfig.providers, server.providers()] });
  });

  async function open(path: string) {
    const harness = await RouterTestingHarness.create(path);
    const page = harness.fixture.nativeElement as HTMLElement;
    const settle = async () => {
      for (let i = 0; i < 4; i++) {
        await new Promise((resolve) => setTimeout(resolve, 5));
        await harness.fixture.whenStable();
      }
    };
    await settle();
    const text = () => page.textContent!.replace(/\s+/g, ' ');
    const button = (name: string) =>
      [...page.querySelectorAll('button')].find((b) => b.textContent!.trim() === name)!;
    const field = <T extends HTMLElement = HTMLInputElement>(name: string) =>
      page.querySelector<T & HTMLInputElement>(`[name=${name}]`)!;
    const set = (name: string, value: string) => {
      const input = field(name);
      input.value = value;
      input.dispatchEvent(new Event(input.tagName === 'SELECT' ? 'change' : 'input'));
    };
    const chosen = (name: string) => {
      const select = field<HTMLSelectElement>(name) as unknown as HTMLSelectElement;
      return select.options[select.selectedIndex].textContent!.trim();
    };
    return { page, settle, text, button, field, set, chosen };
  }

  it('lists profiles by codec, then resolution', async () => {
    const video = (displayName: string, codec: string, height: number) => ({
      ...NVENC,
      id: displayName,
      displayName,
      video: { ...NVENC.video, codec, height },
    });
    const audio = { id: 'aac', displayName: 'AAC', kind: 'AUDIO', audio: { codec: 'AAC' } };
    server.on('GET /v1/transcodeProfiles', {
      body: {
        transcodeProfiles: [
          audio,
          video('HEVC 720', 'HEVC', 720),
          video('H.264 1080', 'H264', 1080),
          video('AV1 480', 'AV1', 480),
          video('H.264 480', 'H264', 480),
        ],
      },
    });
    const app = await open('/jobs/profiles');
    const names = [...app.page.querySelectorAll('[data-testid=profile] a')].map((a) =>
      a.textContent!.trim(),
    );
    expect(names).toEqual(['H.264 480', 'H.264 1080', 'HEVC 720', 'AV1 480', 'AAC']);
  });

  it('keeps an encoder that no worker has now chosen and named, through a save', async () => {
    server.on('PATCH /v1/transcodeProfiles/uhd', (call) => ({
      body: { ...NVENC, ...(call.body as object), renditionCount: 12, etag: 'e2' },
    }));
    const app = await open('/jobs/profiles/uhd');
    expect(app.chosen('videoEncoder')).toBe('hevc_nvenc (not connected)');
    expect(app.button('Save').disabled).toBe(true);

    app.set('displayName', 'UHD');
    await app.settle();
    expect(app.text()).not.toContain('stale');
    app.set('width', '2560');
    await app.settle();
    expect(app.text()).toContain('12 copies already made with this profile stale');

    app.button('Save').click();
    await app.settle();
    const [patch] = server.called('PATCH /v1/transcodeProfiles/uhd');
    expect(patch.query.get('updateMask')).toBe('displayName,video');
    expect(patch.body).toMatchObject({
      etag: 'e1',
      video: { encoder: 'hevc_nvenc', width: 2560, crf: 18, bitrateBps: '20000000' },
    });
    expect(app.chosen('videoEncoder')).toBe('hevc_nvenc (not connected)');
  });

  it('copies a profile, and shows what the server refuses on the field', async () => {
    server.on('POST /v1/transcodeProfiles', {
      status: 400,
      body: error(400, 'INVALID_ARGUMENT', 'must be even', 'transcodeProfile.video.width'),
    });
    const app = await open('/jobs/add-profile?from=uhd');
    expect(app.field('displayName').value).toBe('4K HEVC copy');
    app.set('id', 'uhd-copy');
    app.button('Create').click();
    await app.settle();
    const [made] = server.called('POST /v1/transcodeProfiles');
    expect(made.query.get('id')).toBe('uhd-copy');
    expect(made.body).toMatchObject({ video: { encoder: 'hevc_nvenc' } });
    expect(app.field('width').closest('label')!.textContent).toContain('must be even');
  });

  it('starts an audio profile with the audio fields', async () => {
    server.on('POST /v1/transcodeProfiles', { body: { id: 'opus' } });
    const app = await open('/jobs/add-profile?kind=audio');
    expect(app.field('videoCodec')).toBeNull();
    app.set('id', 'opus');
    app.set('audioCodec', '2');
    app.set('trackMode', '3');
    app.set('languages', 'en, ja');
    app.button('Create').click();
    await app.settle();
    expect(server.called('POST /v1/transcodeProfiles')[0].body).toMatchObject({
      kind: 'AUDIO',
      audio: { codec: 'OPUS', bitrateBps: '160000' },
      audioTracks: { mode: 'BY_LANGUAGE', languageCodes: ['en', 'ja'] },
    });
  });

  it('only shows a profile to those who do not manage the server', async () => {
    permissions = ['LIBRARY_READ', 'TRANSCODE_MANAGE'];
    const list = await open('/jobs/profiles');
    expect(list.text()).toContain('HEVC 3840×2160, CRF 18, hevc_nvenc');
    expect(list.text()).not.toContain('New video profile');
    expect(list.page.querySelector('app-actions')).toBeNull();
  });
});
