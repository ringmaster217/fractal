import { TestBed } from '@angular/core/testing';
import { Router } from '@angular/router';
import { RouterTestingHarness } from '@angular/router/testing';
import { type DescMessage } from '@bufbuild/protobuf';
import { SettingsSchema } from '@gen/fractal/v1/settings_pb';

import { ALL_PERMISSIONS, FakeServer, user } from '../../../testing/server';
import { appConfig } from '../../app.config';
import { TABS } from './settings-fields';

/** Set by the server, never by an update. */
const OUTPUT_ONLY = ['tmdbApiKeySet', 'tmdbApiKeyHint', 'updateTime', 'etag'];

/** The paths of every field a settings update can write. */
function writable(message: DescMessage, prefix = ''): string[] {
  return message.fields.flatMap((field) => {
    if (!prefix && OUTPUT_ONLY.includes(field.localName)) {
      return [];
    }
    const path = prefix + field.localName;
    if (field.fieldKind === 'message' && field.message.typeName !== 'google.protobuf.Duration') {
      return writable(field.message, `${path}.`);
    }
    return [path];
  });
}

const SETTINGS = {
  serverName: 'Den',
  metadataLanguage: 'en',
  tmdbApiKeySet: true,
  tmdbApiKeyHint: '…abcd',
  etag: 'e1',
  transcoding: { segmentDuration: '6s', defaultTaskMaxAttempts: 3 },
  scanning: { scanOnStartup: true, scanInterval: '21600s' },
  imageCache: { maxSizeBytes: '10000000000' },
  trickplay: { enabled: true, widths: [320] },
};

describe('server settings', () => {
  let server: FakeServer;

  beforeEach(() => {
    server = new FakeServer()
      .signedIn()
      .on('GET /v1/serverInfo', { body: { serverName: 'Den', version: '1' } })
      .on('GET /v1/users/me', { body: user(ALL_PERMISSIONS) })
      .on('GET /v1/settings', { body: SETTINGS })
      .on('GET /v1/transcodeProfiles', {
        body: { transcodeProfiles: [{ id: 'p1', displayName: '720p', kind: 'VIDEO' }] },
      })
      .on('GET /v1/storageLocations', { body: {} })
      .on('GET /v1/transcodeCapabilities', { body: {} })
      .on('GET /v1/softwareUpdate', {
        body: {
          currentVersion: 'v1.0.0',
          latestVersion: 'v1.1.0',
          releaseUrl: 'https://releases.test/tag/v1.1.0',
          state: 'WAITING_FOR_IDLE',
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
    const input = (field: string) =>
      page.querySelector<HTMLInputElement>(`[data-field="${field}"] input`)!;
    const fill = async (field: string, value: string) => {
      input(field).value = value;
      input(field).dispatchEvent(new Event('input'));
      await settle();
    };
    const click = async (element: HTMLElement) => {
      element.click();
      await settle();
    };
    const tab = (name: string) =>
      [...page.querySelectorAll<HTMLElement>('[role=tab]')].find(
        (t) => t.textContent!.replace('•', '').trim() === name,
      )!;
    return { harness, page, settle, text, button, input, fill, click, tab };
  }

  it('has a control for every setting that can be written, on twelve tabs', () => {
    const offered = TABS.flatMap((t) => t.sections.flatMap((s) => s.fields.map((f) => f.path)));
    expect([...offered].sort()).toEqual(writable(SettingsSchema).sort());
    expect(TABS).toHaveLength(12);
  });

  it('says which speech models are downloaded, and which no worker can get', async () => {
    const online = (name: string) => ({ name, availability: 'ONLINE' });
    server.on('GET /v1/transcodeCapabilities', {
      body: {
        whisperModels: [online('tiny')],
        downloadableWhisperModels: [online('tiny'), online('base')],
      },
    });
    const app = await open('/admin/settings?tab=transcription');
    const options = [...app.page.querySelectorAll('[data-field="transcription.model"] option')].map(
      (o) => o.textContent!.trim(),
    );
    expect(options).toContain('tiny');
    expect(options).toContain('base — downloaded when first used');
    expect(options).toContain('small — no worker has it');
  });

  it('saves only the fields changed on the tab it saves', async () => {
    server.on('PATCH /v1/settings', {
      body: { ...SETTINGS, serverName: 'Attic', etag: 'e2' },
    });
    const app = await open('/admin/settings');
    expect(app.button('Save').disabled).toBe(true);
    await app.fill('serverName', 'Attic');

    await app.click(app.tab('Transcoding'));
    await app.fill('transcoding.segmentDuration', '4s');
    await app.click(app.tab('General'));
    await app.click(app.button('Save'));

    const [first] = server.called('PATCH /v1/settings');
    expect(first.query.get('updateMask')).toBe('serverName');
    expect(first.body).toMatchObject({ serverName: 'Attic', etag: 'e1' });

    // The other tab's edit is still there, to be saved against the new etag.
    await app.click(app.tab('Transcoding'));
    expect(app.input('transcoding.segmentDuration').value).toBe('4s');
    await app.click(app.button('Save'));
    const second = server.called('PATCH /v1/settings')[1];
    expect(second.query.get('updateMask')).toBe('transcoding.segmentDuration');
    expect(second.body).toMatchObject({ etag: 'e2', transcoding: { segmentDuration: '4s' } });
  });

  it('keeps the edits when another administrator saved first', async () => {
    server.on('PATCH /v1/settings', {
      status: 409,
      body: { error: { code: 409, status: 'ABORTED', message: 'stale' } },
    });
    const app = await open('/admin/settings');
    await app.fill('serverName', 'Attic');
    await app.click(app.button('Save'));
    expect(app.text()).toContain('Someone else changed the settings.');

    server.on('GET /v1/settings', {
      body: { ...SETTINGS, metadataLanguage: 'de', etag: 'e9' },
    });
    await app.click(app.button('Load their changes'));
    expect(app.input('serverName').value).toBe('Attic');
    expect(app.input('metadataLanguage').value).toBe('de');

    server.on('PATCH /v1/settings', { body: { ...SETTINGS, serverName: 'Attic' } });
    await app.click(app.button('Save'));
    const saved = server.called('PATCH /v1/settings')[1];
    expect(saved.query.get('updateMask')).toBe('serverName');
    expect(saved.body).toMatchObject({ etag: 'e9' });
  });

  it('says what is wrong beside its field', async () => {
    server.on('PATCH /v1/settings', {
      status: 400,
      body: {
        error: {
          code: 400,
          status: 'INVALID_ARGUMENT',
          message: 'invalid',
          details: [
            {
              '@type': 'type.googleapis.com/google.rpc.BadRequest',
              fieldViolations: [
                { field: 'settings.transcoding.segmentDuration', description: 'too short' },
              ],
            },
          ],
        },
      },
    });
    const app = await open('/admin/settings?tab=transcoding');
    await app.fill('transcoding.segmentDuration', 'soon');
    expect(app.text()).toContain('Write a time such as 30s');
    expect(app.button('Save').disabled).toBe(true);

    await app.fill('transcoding.segmentDuration', '0.1s');
    await app.click(app.button('Save'));
    const field = app.page.querySelector('[data-field="transcoding.segmentDuration"]')!;
    expect(field.textContent).toContain('too short');
  });

  it('removes the TMDB key only when asked', async () => {
    server.on('PATCH /v1/settings', { body: { ...SETTINGS, tmdbApiKeySet: false } });
    const app = await open('/admin/settings');
    expect(app.text()).toContain('A key is set, ending …abcd.');
    await app.click(app.button('Remove key'));
    await app.click(app.button('Save'));
    const [call] = server.called('PATCH /v1/settings');
    expect(call.query.get('updateMask')).toBe('tmdbApiKey');
  });

  it('shows the version there is and installs it when asked', async () => {
    server.on('POST /v1/softwareUpdate:install', {
      body: { currentVersion: 'v1.0.0', latestVersion: 'v1.1.0', state: 'RESTARTING' },
    });
    const app = await open('/admin/settings');
    expect(app.text()).toContain('Running v1.0.0');
    expect(app.text()).toContain('v1.1.0 release notes');
    expect(app.text()).toContain('once nothing is being watched');

    await app.click(app.button('Update now'));
    expect(server.called('POST /v1/softwareUpdate:install')).toHaveLength(0);
    await app.click(app.button('Update'));
    expect(server.called('POST /v1/softwareUpdate:install')).toHaveLength(1);
    expect(app.text()).toContain('Restarting into the new version');
    expect(app.button('Update now')).toBeUndefined();
  });

  it('offers no installation to a server that cannot', async () => {
    server
      .on('GET /v1/softwareUpdate', {
        body: { currentVersion: 'v1.0.0', state: 'AVAILABLE', blocker: 'CONTAINER' },
      })
      .on('POST /v1/softwareUpdate:check', {
        body: { currentVersion: 'v1.0.0', state: 'UP_TO_DATE', blocker: 'CONTAINER' },
      });
    const app = await open('/admin/settings');
    expect(app.text()).toContain('pull the new image');
    expect(app.button('Update now')).toBeUndefined();
    await app.click(app.button('Check now'));
    expect(app.text()).toContain('This is the latest version.');
  });

  it('asks before leaving with changes not saved', async () => {
    server.on('GET /v1/users', { body: {} });
    const app = await open('/admin/settings');
    await app.fill('serverName', 'Attic');

    // The navigation waits for the answer, so the page is never stable meanwhile.
    const router = TestBed.inject(Router);
    const leaving = router.navigateByUrl('/admin/users');
    await vi.waitFor(() => expect(app.text()).toContain('Leave without saving?'));
    app.button('Cancel').click();
    expect(await leaving).toBe(false);
    await app.settle();
    expect(app.input('serverName').value).toBe('Attic');
  });
});
