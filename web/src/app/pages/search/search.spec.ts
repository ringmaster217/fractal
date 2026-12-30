import { TestBed } from '@angular/core/testing';
import { Router } from '@angular/router';
import { RouterTestingHarness } from '@angular/router/testing';

import { ALL_PERMISSIONS, FakeServer, type Reply, user } from '../../../testing/server';
import { appConfig } from '../../app.config';
import { Auth } from '../../core/auth/auth';
import { WEB_SOCKET } from '../../core/events';
import { segments } from '../../shared/highlight';
import { SUGGEST_AFTER_MS } from '../../shell/search-box';

const SUGGEST = 'GET /v1:searchSuggest';
const SEARCH = 'GET /v1:search';

const HTML_TITLE = '<img src=x onerror=alert(1)> Heat';
const FOUND = {
  results: [
    {
      type: 'MOVIE',
      movie: { id: 'm_heat', title: HTML_TITLE, releaseDate: { year: 1995 }, runtime: '600s' },
      highlights: { title: '&lt;img src=x onerror=alert(1)&gt; <em>Heat</em>' },
    },
    {
      type: 'EPISODE',
      episode: { id: 'ep_1', tvShowId: 'tv_1', seasonNumber: 1, episodeNumber: 2, title: 'Pilot' },
      highlights: { overview: 'They turn up the <em>heat</em>.' },
      matchReasons: ['OVERVIEW'],
    },
  ],
  groupCounts: { MOVIE: 7, EPISODE: 1, TV_SHOW: 0, SEASON: 0, PERSON: 0 },
  queryInterpretation: { normalizedQuery: 'heat' },
  totalSize: 8,
};

describe('search', () => {
  let server: FakeServer;

  beforeEach(async () => {
    server = new FakeServer()
      .signedIn()
      .on('GET /v1/serverInfo', { body: { serverName: 'Den', version: '1' } })
      .on('GET /v1/users/me', { body: user(ALL_PERMISSIONS) })
      .on('POST /v1/events:createTicket', { body: { ticket: 'et_1' } })
      .on('GET /v1/tvShows/tv_1', { body: { title: 'Severance' } })
      .on(SEARCH, { body: FOUND });
    TestBed.configureTestingModule({
      providers: [
        ...appConfig.providers,
        server.providers(),
        {
          provide: WEB_SOCKET,
          useValue: () => ({ close: () => undefined, send: () => undefined }),
        },
      ],
    });
    await TestBed.inject(Auth).loadUser();
  });

  async function at(address: string) {
    const harness = await RouterTestingHarness.create(address);
    const page = harness.fixture.nativeElement as HTMLElement;
    const settle = async (ms = 0) => {
      for (let i = 0; i < 4; i++) {
        await new Promise((resolve) => setTimeout(resolve, i === 0 ? ms : 0));
        await harness.fixture.whenStable();
      }
    };
    await settle();
    const box = () => page.querySelector<HTMLInputElement>('input[role=combobox]')!;
    const type = (text: string) => {
      box().value = text;
      box().dispatchEvent(new Event('input'));
    };
    const press = (key: string, target: EventTarget = box()) =>
      target.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true }));
    const options = () => [...page.querySelectorAll('[role=option]')];
    const text = () => page.textContent!.replace(/\s+/g, ' ');
    return { harness, page, settle, box, type, press, options, text };
  }

  it('reads snippets as text with marks', () => {
    expect(segments('&lt;b&gt; <em>Tom &amp; Jerry</em>&#39;s &amp;lt;')).toEqual([
      { text: '<b> ', marked: false },
      { text: 'Tom & Jerry', marked: true },
      { text: "'s &lt;", marked: false },
    ]);
  });

  it('shows a title that holds HTML as text, and counts by type', async () => {
    const { page, text, settle } = await at('/search?q=heat');
    await settle();
    expect(page.querySelector('main img[src="x"]')).toBeNull();
    expect(text()).toContain(HTML_TITLE);
    expect([...page.querySelectorAll('mark')].map((m) => m.textContent)).toEqual(['Heat', 'heat']);
    expect([...page.querySelectorAll('[role=tab]')].map((t) => t.textContent!.trim())).toEqual([
      'All (8)',
      'Movies (7)',
      'TV Shows (0)',
      'Episodes (1)',
      'People (0)',
    ]);
    expect(text()).toContain('Show all 7');
    expect(text()).toContain('Severance · S01E02');
    expect(page.querySelector('main a[href="/episodes/ep_1"]')).not.toBeNull();
    expect(page.querySelector('[data-testid=corrected]')).toBeNull();
  });

  it('asks for one type when its tab is chosen, a page at a time', async () => {
    server.on(SEARCH, (call) => ({
      body: !call.query.get('types')
        ? FOUND
        : call.query.get('pageToken')
          ? { results: [{ type: 'MOVIE', movie: { id: 'm_2', title: 'Second' } }] }
          : { results: [FOUND.results[0]], nextPageToken: 'p2' },
    }));
    const { page, text, settle } = await at('/search?q=heat&type=movie');
    await settle();
    expect(server.called(SEARCH).at(-1)!.query.get('types')).toBe('MOVIE');
    const button = (name: string) =>
      [...page.querySelectorAll('button')].find((b) => b.textContent!.trim() === name)!;
    button('Load more').click();
    await settle();
    expect(text()).toContain('Second');
    expect(text()).toContain(HTML_TITLE);
    expect(button('Load more')).toBeUndefined();
  });

  it('says what a misspelt query was taken for', async () => {
    server.on(SEARCH, {
      body: {
        ...FOUND,
        queryInterpretation: { corrected: true },
        results: [{ ...FOUND.results[0], highlights: { title: '<em>Heat</em>' } }],
      },
    });
    const { page } = await at('/search?q=haet');
    expect(page.querySelector('[data-testid=corrected]')!.textContent!.trim()).toBe(
      'Showing results for Heat',
    );
  });

  it('says when there is nothing', async () => {
    server.on(SEARCH, { body: { totalSize: 0 } });
    const { text } = await at('/search?q=zzz');
    expect(text()).toContain('No results for “zzz”');
  });

  const suggestion = (name: string) => ({ type: 'MOVIE', id: `m_${name}`, text: name });

  it('suggests while typing, and never out of turn', async () => {
    const answers = new Map<string, (reply: Reply) => void>();
    server.on(
      SUGGEST,
      (call) => new Promise((resolve) => answers.set(call.query.get('query')!, resolve)),
    );
    const { type, options, settle, box } = await at('/search');
    box().dispatchEvent(new Event('focus'));
    type('h');
    type('he');
    // Only what is left standing after a pause is asked.
    await settle(SUGGEST_AFTER_MS + 30);
    type('hea');
    await settle(SUGGEST_AFTER_MS + 30);
    expect([...answers.keys()]).toEqual(['he', 'hea']);
    answers.get('hea')!({ body: { suggestions: [suggestion('Heat')] } });
    await settle();
    answers.get('he')!({ body: { suggestions: [suggestion('Hell')] } });
    await settle();
    expect(options().map((o) => o.textContent)).toEqual([expect.stringContaining('Heat')]);
  });

  it('goes to what is chosen, or to the results, and remembers', async () => {
    server.on(SUGGEST, {
      body: {
        suggestions: [
          suggestion('Heat'),
          { type: 'SEASON', id: '2', tvShowId: 'tv_1', text: 'Season 2' },
        ],
      },
    });
    const { type, press, options, settle, box, text } = await at('/search');
    const router = TestBed.inject(Router);
    box().dispatchEvent(new Event('focus'));
    type('he');
    await settle(SUGGEST_AFTER_MS + 30);
    press('ArrowUp');
    await settle();
    expect(box().getAttribute('aria-activedescendant')).toBe('suggestion-1');
    expect(options()[1].getAttribute('aria-selected')).toBe('true');
    server.on('GET /v1/tvShows/tv_1/seasons', { body: {} });
    press('Enter');
    await settle();
    expect(router.url).toBe('/tv/tv_1?season=2');

    box().dispatchEvent(new Event('focus'));
    type('bad heat');
    press('Enter');
    await settle();
    expect(router.url).toBe('/search?q=bad%20heat');
    expect(box().value).toBe('bad heat');

    await router.navigateByUrl('/search');
    await settle();
    expect(box().value).toBe('');
    expect(text()).toContain('Clear bad heat he');
  });

  it('is reached with the slash key', async () => {
    const { press, box, harness } = await at('/search?q=heat');
    document.body.append(harness.fixture.nativeElement as HTMLElement);
    box().blur();
    press('/', document.body);
    expect(document.activeElement).toBe(box());
  });
});
