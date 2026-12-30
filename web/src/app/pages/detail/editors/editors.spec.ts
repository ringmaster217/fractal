import { TestBed } from '@angular/core/testing';
import { RouterTestingHarness } from '@angular/router/testing';

import { ALL_PERMISSIONS, error, FakeServer, user } from '../../../../testing/server';
import { appConfig } from '../../../app.config';
import { WEB_SOCKET } from '../../../core/events';
import { Player } from '../../../player/player';
import { parseTimecode, parseVtt, shown, timecode, toDuration } from './timing';

const MOVIE = {
  id: 'm_heat',
  title: 'Heat',
  etag: 'v1',
  source: {
    duration: '600s',
    subtitles: [
      {
        streamIndex: 2,
        codec: 'subrip',
        languageCode: 'en',
        extractionState: 'EXTRACTABLE',
      },
      {
        streamIndex: 3,
        codec: 'hdmv_pgs_subtitle',
        languageCode: 'fr',
        extractionState: 'NOT_EXTRACTABLE',
        notExtractableReason: 'IMAGE_BASED_FORMAT',
      },
    ],
  },
  playback: { state: 'READY', videoRenditions: [{}] },
};

const TRACK = {
  id: 'sub_en',
  movieId: 'm_heat',
  languageCode: 'en',
  displayLabel: 'English',
  format: 'SRT',
  origin: 'UPLOADED',
  enabled: true,
  timing: { rateFactor: 1 },
  syncState: 'UNADJUSTED',
  cueCount: 2,
  etag: 't1',
};

const VTT = `WEBVTT

00:00:12.000 --> 00:00:14.000
<i>Told you</i> &amp; told you

00:01:00.500 --> 00:01:02.000
Again
`;

const MARKER = {
  id: 'mk_1',
  type: 'INTRO',
  startTime: '10s',
  endTime: '40s',
  skipToTime: '40s',
  source: 'DETECTED',
  confidence: 0.82,
  enabled: true,
  etag: 'm1',
};

const BASE = '/v1/movies/m_heat';

describe('times in a video', () => {
  it('are read and written to the millisecond', () => {
    expect(timecode(3723.45)).toBe('1:02:03.450');
    expect(timecode(90)).toBe('0:01:30');
    expect(parseTimecode('1:02:03.45')).toBe(3723.45);
    expect(parseTimecode('2:03')).toBe(123);
    expect(parseTimecode('90,5')).toBe(90.5);
    expect(parseTimecode('soon')).toBeNull();
    expect(toDuration(-2.5)).toEqual({ seconds: -2n, nanos: -500_000_000 });
  });

  it('are shifted and stretched as the server does it', () => {
    expect(shown(100, { offset: -2, rate: 1.5, anchor: 10 })).toBe(143);
    expect(shown(1, { offset: -5, rate: 1, anchor: 0 })).toBe(0);
  });

  it('are read from WebVTT with their lines', () => {
    expect(parseVtt(VTT)).toEqual([
      { start: 12, end: 14, text: 'Told you & told you' },
      { start: 60.5, end: 62, text: 'Again' },
    ]);
  });
});

describe('the subtitles, transcript and markers of a title', () => {
  let server: FakeServer;

  beforeEach(() => {
    server = new FakeServer()
      .signedIn()
      .on('GET /v1/serverInfo', { body: { serverName: 'Den', version: '1' } })
      .on('GET /v1/users/me', { body: user(ALL_PERMISSIONS) })
      .on(`GET ${BASE}`, { body: MOVIE })
      .on('GET /v1/transcodeJobs', { body: {} })
      .on(`GET ${BASE}/subtitles`, { body: { subtitles: [TRACK] } })
      .on(`GET ${BASE}/subtitles/sub_en/content`, { body: {} })
      .on(`GET ${BASE}/transcript`, { body: { state: 'ABSENT' } })
      .on(`GET ${BASE}/markers`, { body: { markers: [MARKER] } });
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

  async function open() {
    const harness = await RouterTestingHarness.create('/movies/m_heat');
    const page = harness.fixture.nativeElement as HTMLElement;
    const settle = async () => {
      for (let i = 0; i < 5; i++) {
        await new Promise((resolve) => setTimeout(resolve));
        await harness.fixture.whenStable();
      }
    };
    await settle();
    const button = (name: string) =>
      [...document.body.querySelectorAll('button')].find(
        (b) => (b.getAttribute('aria-label') ?? b.textContent)!.trim() === name,
      ) as HTMLButtonElement;
    const click = async (name: string) => {
      button(name).click();
      await settle();
    };
    const fill = async (name: string, value: string) => {
      const input = document.body.querySelector<HTMLInputElement>(`[name="${name}"]`)!;
      input.value = value;
      input.dispatchEvent(new Event('input'));
      input.dispatchEvent(new Event('change'));
      await settle();
    };
    const text = () => page.textContent!.replace(/\s+/g, ' ');
    return { page, settle, button, click, fill, text };
  }

  it('lists what there is and says why a stream cannot be taken out', async () => {
    const app = await open();
    expect(app.text()).toContain('English · Uploaded · SRT · 2 lines');
    expect(app.text()).toContain('pictures, not text');
    expect(app.text()).toContain('Automatic alignment needs a transcript.');
    expect(app.button('Auto-align').disabled).toBe(true);
    expect(app.text()).toContain('Not transcribed.');
    expect(app.text()).toContain('Intro 0:00:10 to 0:00:40');
    expect(app.text()).toContain('Detected, 82% sure');
  });

  it('keeps all of it from those who may change nothing', async () => {
    server.on('GET /v1/users/me', { body: user(['LIBRARY_READ']) });
    const app = await open();
    expect(app.page.querySelector('h1')?.textContent).toContain('Heat');
    expect(app.text()).not.toContain('Subtitle tracks');
    expect(server.called(`GET ${BASE}/markers`)).toHaveLength(0);
  });

  it('previews a shift, saves it and plays it', async () => {
    const app = await open();
    const tried = vi.spyOn(TestBed.inject(Player), 'tryOut').mockResolvedValue();
    // The fake server answers in JSON, so the track's text is put in place of it.
    const response = vi.spyOn(Response.prototype, 'text').mockResolvedValue(VTT);
    await app.click('Timing');
    response.mockRestore();
    await app.click('−1 s');
    await app.click('−1 s');
    const [first] = app.page.querySelectorAll('[data-testid=cue]');
    expect([...first.querySelectorAll('td')].map((td) => td.textContent!.trim())).toEqual([
      '0:00:12',
      '0:00:10',
      'Told you & told you',
    ]);

    server.on(`PATCH ${BASE}/subtitles/sub_en`, {
      body: {
        ...TRACK,
        timing: { offset: '-2s', rateFactor: 1 },
        syncState: 'MANUAL',
        etag: 't2',
      },
    });
    await app.click('Save and try in the player');
    const [call] = server.called(`PATCH ${BASE}/subtitles/sub_en`);
    expect(call.query.get('updateMask')).toBe('timing');
    expect(call.body).toEqual({
      etag: 't1',
      timing: { offset: '-2s', rateFactor: 1, anchorTime: '0s' },
    });
    expect(tried).toHaveBeenCalledWith({ kind: 'movie', id: 'm_heat' }, 7, 'sub_en');
    expect(app.text()).toContain('Timed by hand (−2 s)');
  });

  it('proposes an alignment and applies it only when told to', async () => {
    server.on(`GET ${BASE}/transcript`, { body: { state: 'SUCCEEDED', languageCode: 'en' } });
    server.on(`POST ${BASE}/subtitles/sub_en:autoAlign`, (call) => ({
      body: {
        id: 'op_1',
        done: true,
        response: {
          '@type': 'type.googleapis.com/fractal.v1.AlignmentResult',
          offset: '-2.400s',
          rateFactor: 1,
          confidence: 0.4,
          matchedCueCount: 2,
          totalCueCount: 5,
          applied: (call.body as { apply?: boolean }).apply === true,
          notAppliedReason: (call.body as { apply?: boolean }).apply ? '' : 'too unsure',
        },
      },
    }));
    const app = await open();
    await app.click('Auto-align');
    expect(app.text()).toContain('Proposed: shift −2.4 s, confidence 40% (2 of 5 lines heard).');
    expect(app.text()).toContain('too unsure');
    await app.click('Apply');
    const calls = server.called(`POST ${BASE}/subtitles/sub_en:autoAlign`);
    expect(calls.map((c) => c.body)).toEqual([{}, { apply: true, minConfidence: 0 }]);
    expect(app.text()).not.toContain('Proposed:');
  });

  it('changes a marker and shows what the server refuses', async () => {
    const app = await open();
    await app.click('Edit');
    await app.fill('end', '0:00:45');
    server.on(`PATCH ${BASE}/markers/mk_1`, {
      status: 400,
      body: error(400, 'INVALID_ARGUMENT', 'end_time is past the end of the file', 'endTime'),
    });
    await app.click('Save');
    expect(app.text()).toContain('end_time is past the end of the file');
    const [call] = server.called(`PATCH ${BASE}/markers/mk_1`);
    expect(call.query.get('updateMask')).toBe('type,startTime,endTime,skipToTime');
    // Landing at the end is left to follow it.
    expect(call.body).toEqual({ etag: 'm1', type: 'INTRO', startTime: '10s', endTime: '45s' });
  });

  it('adds a marker and queues detection and transcription', async () => {
    server.on(`POST ${BASE}/markers`, { body: { ...MARKER, id: 'mk_2', type: 'CREDITS' } });
    server.on(`POST ${BASE}:detectMarkers`, { body: { id: 'j_1' } });
    server.on(`POST ${BASE}:transcribe`, { body: { id: 'j_2' } });
    const app = await open();
    await app.click('Add marker');
    await app.fill('start', '9:00');
    await app.fill('end', '10:00');
    await app.click('Save');
    expect(server.called(`POST ${BASE}/markers`)[0].body).toEqual({
      type: 'INTRO',
      startTime: '540s',
      endTime: '600s',
    });
    await app.click('Detect markers');
    expect(server.called(`POST ${BASE}:detectMarkers`)).toHaveLength(1);
    await app.click('Transcribe');
    await app.fill('language', 'fr');
    await app.click('Queue');
    expect(server.called(`POST ${BASE}:transcribe`)[0].body).toEqual({
      transcriptionOverride: { languageCode: 'fr' },
    });
  });
});
