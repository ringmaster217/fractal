// The walkthrough of spec section 13, against the real binary: from an empty
// server to a second one that everything was moved to. The steps share the
// servers and build on each other.

import { copyFileSync, mkdirSync, rmSync } from 'node:fs';
import { join, resolve } from 'node:path';

import { AxeBuilder } from '@axe-core/playwright';
import { type Browser, expect, type Page, test } from '@playwright/test';

import { signedIn } from '../support/api.ts';
import { clip } from '../support/media.ts';
import { type Server, startServer } from '../support/server.ts';
import { startTMDB, TMDB_KEY } from '../support/tmdb.ts';
import { cues, playing, position, seek, signIn, stopPlayer } from '../support/ui.ts';

const WORK = resolve(import.meta.dirname, '../.work');
const PASSWORD = 'correct horse battery';
const GUEST_PASSWORD = 'a long enough password';

const first = {
  films: join(WORK, 'first/media/films'),
  tv: join(WORK, 'first/media/tv'),
  cache: join(WORK, 'first/cache'),
};
// The same media at other paths, as on a new machine.
const second = {
  films: join(WORK, 'second/library/films'),
  tv: join(WORK, 'second/library/tv'),
  cache: join(WORK, 'second/cache'),
  archive: join(WORK, 'second/library/export.tar.zst'),
};
const FILES = [
  ['films', 'Alien (1979).mkv', 90],
  ['films', 'Arrival (2016).mkv', 20],
  ['tv', 'Severance/Season 01/Severance - S01E01.mkv', 20],
  ['tv', 'Severance/Season 01/Severance - S01E02.mkv', 20],
] as const;

/** A line every ten seconds, each naming when it is said. */
const SRT = Array.from({ length: 9 }, (_, i) => {
  const at = (s: number) => `00:0${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')},000`;
  return `${i + 1}\n${at(i * 10)} --> ${at(i * 10 + 8)}\nLine at ${i * 10} seconds\n`;
}).join('\n');

test.describe.configure({ mode: 'serial' });

let tmdb: Awaited<ReturnType<typeof startTMDB>>;
let server: Server;
let other: Server | undefined;
let owner: Page;
/** Errors thrown in any page. */
const thrown: string[] = [];
/** The owner's place in Alien, to be found again on the second server. */
let resumeAt = 0;
let alien = '';

async function newPage(browser: Browser): Promise<Page> {
  const context = await browser.newContext();
  const page = await context.newPage();
  page.on('pageerror', (error) => thrown.push(`${page.url()}: ${error.message}`));
  return page;
}

function serverEnv(media: string, cache: string): Record<string, string> {
  return {
    FRACTAL_BROWSE_ROOTS: `${media}:${cache}`,
    FRACTAL_TMDB_URL: `${tmdb.url}/3`,
    FRACTAL_TMDB_IMAGE_URL: `${tmdb.url}/img`,
  };
}

test.beforeAll(async ({ browser }) => {
  rmSync(WORK, { recursive: true, force: true });
  for (const [i, [library, name, seconds]] of FILES.entries()) {
    clip(join(first[library], name), seconds, 300 + 100 * i);
    mkdirSync(join(second[library], name, '..'), { recursive: true });
    copyFileSync(join(first[library], name), join(second[library], name));
  }
  mkdirSync(first.cache, { recursive: true });
  mkdirSync(second.cache, { recursive: true });
  tmdb = await startTMDB(join(WORK, 'tmdb'));
  server = await startServer(
    join(WORK, 'first/server'),
    serverEnv(join(WORK, 'first/media'), first.cache),
  );
  owner = await newPage(browser);
});

test.afterAll(async () => {
  await server?.stop();
  await other?.stop();
  tmdb?.close();
});

/** The pages of setting a new server up. */
async function setUp(page: Page, base: string, films: string, cache: string): Promise<void> {
  await page.goto(base);
  await expect(page).toHaveURL(/\/setup/);
  await page.getByLabel('Server name').fill('End to end');
  await page.getByLabel('Username').fill('owner');
  await page.getByLabel('Password', { exact: true }).fill(PASSWORD);
  await page.getByLabel('Confirm password').fill(PASSWORD);
  await page.getByRole('button', { name: 'Create account' }).click();

  await page.getByLabel(/TMDB API key/).fill(TMDB_KEY);
  await page.getByRole('button', { name: 'Save' }).click();

  await page.getByLabel('Name', { exact: true }).fill('Cache');
  await page.getByLabel('Folder on the server').fill(cache);
  await page.getByRole('button', { name: 'Add storage' }).click();

  await expect(page.getByRole('button', { name: 'Add library and finish' })).toBeVisible();
  await page.getByLabel('Name', { exact: true }).fill('Films');
  await page.getByLabel('Folder on the server').fill(films);
  await page.getByRole('button', { name: 'Add library and finish' }).click();
  await expect(page).toHaveURL(`${base}/`);
}

async function addShows(page: Page, base: string, directory: string): Promise<void> {
  await page.goto(`${base}/admin/libraries`);
  await page.getByRole('button', { name: 'Add library' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel(/^ID/).fill('shows');
  await dialog.getByLabel('Name', { exact: true }).fill('Shows');
  await dialog.getByLabel('Type').selectOption({ label: 'TV shows' });
  await dialog.getByLabel('Folder 1').fill(directory);
  await dialog.getByRole('button', { name: 'Add', exact: true }).click();
  await expect(dialog).toBeHidden();
  await page.getByRole('button', { name: 'Actions for Shows' }).click();
  await page.getByRole('menuitem', { name: 'Scan now' }).click();
  const row = page.getByTestId('library').filter({ hasText: 'Shows' });
  await expect(row.getByRole('cell', { name: '2', exact: true })).toBeVisible();
}

/** Queues what the server's defaults make of a film, and waits for it. */
async function transcoded(base: string, id: string): Promise<void> {
  const api = await signedIn(base, 'owner', PASSWORD);
  await expect
    .poll(async () => (await api.get<{ state?: string }>(`/v1/transcodeJobs/${id}`)).state, {
      timeout: 90_000,
    })
    .toBe('SUCCEEDED');
}

async function openMovie(page: Page, base: string, title: string): Promise<void> {
  await page.goto(`${base}/movies`);
  // Beside the middle of the poster, where the button that plays it is.
  await page.getByRole('link', { name: new RegExp(title) }).click({ position: { x: 20, y: 60 } });
  await expect(page.getByRole('heading', { level: 1, name: title })).toBeVisible();
}

test('setup creates the owner, a storage location and a library', async () => {
  await setUp(owner, server.url, first.films, first.cache);
});

test('scanning finds films and shows, and looks them up', async () => {
  await addShows(owner, server.url, first.tv);

  await openMovie(owner, server.url, 'Alien');
  alien = new URL(owner.url()).pathname.split('/').pop()!;
  await expect(owner.getByText('answer a signal')).toBeVisible();
  await expect(owner.getByText('Sigourney Weaver')).toBeVisible();
  const poster = owner.getByRole('img', { name: 'Alien' });
  await expect
    .poll(() => poster.evaluate((img: HTMLImageElement) => img.naturalWidth))
    .toBeGreaterThan(0);

  await owner.goto(`${server.url}/tv`);
  await owner.getByRole('link', { name: /Severance/ }).click();
  await expect(owner.getByRole('heading', { level: 1, name: 'Severance' })).toBeVisible();
  await expect(owner.getByText('Good News About Hell')).toBeVisible();
});

test('a film is transcoded from its page', async () => {
  await openMovie(owner, server.url, 'Alien');
  await expect(owner.getByRole('button', { name: 'Play', exact: true })).toBeHidden();
  await owner.getByRole('button', { name: 'Transcode', exact: true }).click();
  const queued = owner.waitForResponse((r) => r.url().endsWith(':transcode'));
  await owner.getByRole('dialog').getByRole('button', { name: 'Queue' }).click();
  const job = (await (await queued).json()) as { id: string };

  await transcoded(server.url, job.id);
  // The page hears of it without being reloaded.
  await expect(owner.getByRole('button', { name: 'Play', exact: true })).toBeVisible();
  await owner.goto(`${server.url}/jobs/history`);
  await expect(owner.getByTestId('job').filter({ hasText: 'Alien' })).toContainText('SUCCEEDED');
});

test('it plays, and resumes where it was left', async () => {
  await openMovie(owner, server.url, 'Alien');
  await owner.getByRole('button', { name: 'Play', exact: true }).click();
  await playing(owner);
  await seek(owner, 40);
  await playing(owner, 40);
  await stopPlayer(owner);

  await owner.reload();
  const resume = owner.getByRole('button', { name: /Resume from 0:4/ });
  await expect(resume).toBeVisible();
  await owner.goto(server.url);
  await expect(owner.getByRole('link', { name: /Alien/ }).first()).toBeVisible();

  await openMovie(owner, server.url, 'Alien');
  await resume.click();
  await playing(owner, 40);
  await stopPlayer(owner);
});

test('uploaded subtitles are shown, and their timing can be moved', async () => {
  await openMovie(owner, server.url, 'Alien');
  await owner.getByRole('button', { name: 'Add subtitles' }).click();
  const dialog = owner.getByRole('dialog');
  await dialog.getByLabel(/^File/).setInputFiles({
    name: 'alien.srt',
    mimeType: 'application/x-subrip',
    buffer: Buffer.from(SRT),
  });
  await dialog.getByLabel('Language code').fill('en');
  await dialog.getByRole('button', { name: 'Add', exact: true }).click();
  const track = owner.getByTestId('track').filter({ hasText: 'English' });
  await expect(track).toBeVisible();

  const watch = async (line: string) => {
    await owner.getByRole('button', { name: 'Start over' }).click();
    await playing(owner);
    await owner.getByRole('button', { name: 'Subtitles', exact: true }).click();
    await owner.getByRole('menuitemradio', { name: /English/ }).click();
    await seek(owner, 41);
    await expect.poll(() => cues(owner)).toEqual([line]);
    await stopPlayer(owner);
  };
  await watch('Line at 40 seconds');

  await track.getByRole('button', { name: 'Timing' }).click();
  await track.getByLabel('Offset in seconds').fill('20');
  const saved = owner.waitForResponse((r) => r.request().method() === 'PATCH');
  await track.getByRole('button', { name: 'Save', exact: true }).click();
  expect((await saved).ok()).toBe(true);
  await watch('Line at 20 seconds');
});

test('a guest may watch, and no more', async ({ browser }) => {
  await owner.goto(`${server.url}/admin/users`);
  await owner.getByRole('button', { name: 'Add user' }).click();
  const dialog = owner.getByRole('dialog');
  await dialog.getByLabel('Username').fill('casey');
  await dialog.getByLabel(/First password/).fill(GUEST_PASSWORD);
  await dialog.getByLabel('Role').selectOption({ label: 'Guest' });
  await dialog.getByRole('button', { name: 'Add', exact: true }).click();
  await expect(dialog).toBeHidden();

  const guest = await newPage(browser);
  await signIn(guest, server.url, 'casey', GUEST_PASSWORD);
  const rail = guest.getByRole('navigation', { name: 'Sections' });
  await expect(rail.getByRole('link', { name: 'Movies' })).toBeVisible();
  await expect(rail.getByRole('link', { name: 'Admin' })).toHaveCount(0);
  await expect(rail.getByRole('link', { name: 'Jobs' })).toHaveCount(0);
  await guest.goto(`${server.url}/admin/users`);
  await expect(guest).toHaveURL(`${server.url}/`);
  await openMovie(guest, server.url, 'Alien');
  await expect(guest.getByRole('button', { name: 'Play', exact: true })).toBeVisible();
  await expect(guest.getByRole('button', { name: 'Transcode', exact: true })).toHaveCount(0);
  await expect(guest.getByRole('button', { name: 'Add subtitles' })).toHaveCount(0);

  const api = await signedIn(server.url, 'casey', GUEST_PASSWORD);
  expect(await api.status('GET', '/v1/users')).toBe(403);
  expect(await api.status('GET', '/v1/settings')).toBe(403);
  expect(await api.status('POST', `/v1/movies/${alien}:transcode`, {})).toBe(403);
  await guest.context().close();
});

test('an administrator stops a stream, and the viewer is told why', async ({ browser }) => {
  const guest = await newPage(browser);
  await signIn(guest, server.url, 'casey', GUEST_PASSWORD);
  await openMovie(guest, server.url, 'Alien');
  await guest.getByRole('button', { name: 'Play', exact: true }).click();
  await playing(guest);

  await owner.goto(`${server.url}/admin/streams`);
  await owner.getByRole('button', { name: 'Stop the stream of casey' }).click();
  const dialog = owner.getByRole('dialog');
  await dialog.getByLabel(/Message/).fill('Time for dinner.');
  await dialog.getByRole('button', { name: 'Stop stream' }).click();

  await expect(guest.getByRole('alert')).toContainText('Time for dinner.');
  await guest.context().close();
});

test('the main screens have no serious accessibility violations', async ({ browser }) => {
  const found: string[] = [];
  const check = async (page: Page, screen: string) => {
    // Loaded, and nothing still fading in.
    await expect(page.getByText('Loading…')).toHaveCount(0);
    const { violations } = await new AxeBuilder({ page }).analyze();
    for (const v of violations) {
      if (v.impact === 'serious' || v.impact === 'critical') {
        const where = v.nodes.slice(0, 3).map((n) => n.target.join(' '));
        found.push(`${screen}: ${v.id} (${v.help}) at ${where.join(', ')}`);
      }
    }
  };

  const stranger = await newPage(browser);
  await stranger.goto(`${server.url}/sign-in`);
  await expect(stranger.getByRole('button', { name: 'Sign in' })).toBeVisible();
  await check(stranger, 'sign-in');
  await stranger.context().close();

  for (const path of [
    '',
    'movies',
    `movies/${alien}`,
    'tv',
    'search?q=alien',
    'jobs/history',
    'jobs/workers',
    'jobs/profiles',
    'admin/libraries',
    'admin/storage',
    'admin/streams',
    'admin/users',
    'admin/settings',
    'admin/health',
    'admin/api-keys',
    'admin/export',
    'account',
  ]) {
    await owner.goto(`${server.url}/${path}`);
    await expect(owner.locator('main h1, main h2').first()).toBeVisible();
    await check(owner, `/${path}`);
  }

  await owner.goto(`${server.url}/movies/${alien}`);
  await owner.getByRole('button', { name: 'Transcode', exact: true }).click();
  await expect(owner.getByRole('dialog')).toBeVisible();
  await check(owner, 'the transcode dialog');
  await owner.keyboard.press('Escape');
  await owner.getByRole('button', { name: /^(Play|Resume from)/ }).click();
  await playing(owner);
  await check(owner, 'the player');
  await stopPlayer(owner);

  expect(found).toEqual([]);
});

test('everything moves to a second server', async ({ browser }) => {
  const api = await signedIn(server.url, 'owner', PASSWORD);
  const state = await api.get<{ position: string }>(`/v1/users/me/watchStates/${alien}`);
  resumeAt = Number.parseFloat(state.position);
  expect(resumeAt).toBeGreaterThan(1);

  await owner.goto(`${server.url}/admin/export`);
  await owner.getByRole('button', { name: 'New export' }).click();
  const dialog = owner.getByRole('dialog');
  await dialog.getByRole('switch', { name: 'Include passwords and keys' }).click();
  await dialog.getByRole('button', { name: 'Export', exact: true }).click();
  const made = owner.getByTestId('export');
  await expect(made.getByRole('button', { name: 'Download' })).toBeVisible();
  const download = owner.waitForEvent('download');
  await made.getByRole('button', { name: 'Download' }).click();
  await (await download).saveAs(second.archive);
  await server.stop();

  // The new server scans its own copy of the media before it imports.
  other = await startServer(
    join(WORK, 'second/server'),
    serverEnv(join(WORK, 'second/library'), second.cache),
  );
  const page = await newPage(browser);
  await setUp(page, other.url, second.films, second.cache);
  await addShows(page, other.url, second.tv);

  await page.goto(`${other.url}/admin/export`);
  await page.getByLabel(/^Path/).fill(second.archive);
  await page.getByRole('button', { name: 'Check archive' }).click();
  const report = page.getByRole('region', { name: 'What would be imported' });
  await expect(report).toContainText('Not found: 0.');
  // Accounts are never matched by name: the owner is told apart by ID, so say
  // who they are here, and check again.
  await report.getByLabel('Who owner is here').selectOption({ label: 'owner (owner)' });
  await page.getByRole('button', { name: 'Check archive' }).click();
  await expect(report.getByRole('row', { name: /^owner/ })).toContainText('Goes to');
  await report.getByRole('button', { name: 'Import', exact: true }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Import' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Imported.' })).toBeVisible();

  // The users came with their passwords.
  const guest = await signedIn(other.url, 'casey', GUEST_PASSWORD);
  expect(await guest.status('GET', '/v1/users/me')).toBe(200);

  // And the owner is where they were, under the new server's IDs.
  await page.goto(other.url);
  await expect(page.getByRole('link', { name: /Alien/ }).first()).toBeVisible();
  await openMovie(page, other.url, 'Alien');
  const id = new URL(page.url()).pathname.split('/').pop()!;
  expect(id).not.toBe(alien);
  await expect(page.getByTestId('track').filter({ hasText: 'English' })).toBeVisible();

  const moved = await signedIn(other.url, 'owner', PASSWORD);
  const job = await moved.post<{ id: string }>(`/v1/movies/${id}:transcode`);
  await transcoded(other.url, job.id);
  await page.getByRole('button', { name: /^Resume from/ }).click();
  await playing(page, resumeAt - 1);
  expect(await position(page)).toBeLessThan(resumeAt + 20);
  await stopPlayer(page);
  await page.context().close();
});

test('no page threw', () => {
  expect(thrown).toEqual([]);
});
