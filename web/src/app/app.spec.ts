import { TestBed } from '@angular/core/testing';
import { Router } from '@angular/router';
import { RouterTestingHarness } from '@angular/router/testing';

import { ALL_PERMISSIONS, error, FakeServer, session, user } from '../testing/server';
import { appConfig } from './app.config';
import { slug } from './pages/setup';
import { safeRedirect } from './pages/sign-in';

describe('the app', () => {
  let server: FakeServer;

  beforeEach(() => {
    server = new FakeServer().on('GET /v1/serverInfo', {
      body: { serverName: 'Den', version: '1.2.3', apiVersion: 'v1' },
    });
    TestBed.configureTestingModule({ providers: [...appConfig.providers, server.providers()] });
  });

  async function open(path: string) {
    const harness = await RouterTestingHarness.create(path);
    const settle = async () => {
      await new Promise((resolve) => setTimeout(resolve));
      await harness.fixture.whenStable();
    };
    await settle();
    const page = harness.fixture.nativeElement as HTMLElement;
    // A field is an input, or a component holding one.
    const field = (name: string) =>
      page.querySelector<HTMLInputElement>(`input[name=${name}], [name=${name}] input`)!;
    const type = (name: string, value: string) => {
      const input = field(name);
      input.value = value;
      input.dispatchEvent(new Event('input'));
    };
    const submit = async () => {
      page.querySelector('form')!.dispatchEvent(new Event('submit'));
      await settle();
    };
    return { page, field, type, submit, settle, url: () => TestBed.inject(Router).url };
  }

  it('asks a visitor to sign in, then returns them to their page', async () => {
    server.on('POST /v1/auth:signIn', (call) =>
      (call.body as { password: string }).password === 'right'
        ? { body: session(1, ALL_PERMISSIONS) }
        : { status: 401, body: error(401, 'UNAUTHENTICATED', 'wrong username or password') },
    );
    server.on('GET /v1/users/me', { body: user(ALL_PERMISSIONS) });
    const app = await open('/admin/users');
    expect(app.url()).toBe('/sign-in?redirect=%2Fadmin%2Fusers');
    expect(app.page.textContent).toContain('Sign in to Den');

    app.type('username', 'aaron');
    app.type('password', 'wrong');
    await app.submit();
    expect(app.page.textContent).toContain('wrong username or password');

    app.type('password', 'right');
    await app.submit();
    expect(app.url()).toBe('/admin/users');
    expect(app.page.querySelector('h1')?.textContent).toContain('Users');
    expect(app.page.textContent).toContain('1.2.3');
    expect(app.page.textContent).not.toContain('Prism');
    expect(document.title).toBe('Users · Fractal');
  });

  it('keeps a user out of what they may not use', async () => {
    server.signedIn().on('GET /v1/users/me', { body: user(['LIBRARY_READ']) });
    const app = await open('/admin/users');
    expect(app.url()).toBe('/');
    const sections = [...app.page.querySelectorAll('[aria-label=Sections] a')];
    expect(sections.map((a) => a.getAttribute('aria-label'))).toEqual([
      'Home',
      'Movies',
      'TV Shows',
      'Search',
    ]);
  });

  it('signs out from the user menu', async () => {
    server.signedIn().on('GET /v1/users/me', { body: user(ALL_PERMISSIONS) });
    server.on('POST /v1/auth:signOut', { body: {} });
    const app = await open('/movies');
    app.page.querySelector<HTMLButtonElement>('[aria-label^=Account]')!.click();
    await app.settle();
    // The menu is in an overlay, outside the page.
    [...document.querySelectorAll<HTMLButtonElement>('[role=menuitem]')]
      .find((b) => b.textContent?.includes('Sign out'))!
      .click();
    await app.settle();
    expect(server.called('POST /v1/auth:signOut')[0].token).toBe('access-1');
    expect(server.storage.getItem('fractal.credentials')).toBeNull();
    expect(app.url()).toBe('/sign-in');
  });

  it('offers to retry when the server cannot be reached', async () => {
    server.signedIn().on('GET /v1/users/me', {
      status: 503,
      body: error(503, 'UNAVAILABLE', 'starting'),
    });
    const app = await open('/');
    expect(app.page.textContent).toContain('Try again');
    server.on('GET /v1/users/me', { body: user(ALL_PERMISSIONS) });
    [...app.page.querySelectorAll('button')]
      .find((b) => b.textContent?.includes('Try again'))!
      .click();
    await app.settle();
    expect(app.page.querySelector('h1')?.textContent).toContain('Home');
  });

  it('sets up a new server, step by step', async () => {
    server.on('GET /v1/serverInfo', () => ({
      body: { setupRequired: server.called('POST /v1/auth:setup').length === 0 },
    }));
    server.on('POST /v1/auth:setup', { body: session(1, ALL_PERMISSIONS) });
    server.on('PATCH /v1/settings', { body: {} });
    server.on('GET /v1/filesystem:validate', { body: { suitability: 'OK' } });
    server.on('POST /v1/storageLocations', (call) =>
      (call.body as { path: string }).path === '/media/cache'
        ? { body: {} }
        : { status: 400, body: error(400, 'INVALID_ARGUMENT', 'is inside a library', 'path') },
    );
    server.on('POST /v1/libraries', { body: {} });
    server.on('POST /v1/libraries/tv-shows:scan', { body: { id: 'op_1' } });
    server.on('GET /v1/users/me', { body: user(ALL_PERMISSIONS) });

    const app = await open('/');
    expect(app.url()).toBe('/setup');
    app.type('serverName', 'Den');
    app.type('username', 'aaron');
    app.type('password', 'long enough');
    app.type('confirm', 'different');
    await app.submit();
    expect(app.page.textContent).toContain('do not match');
    app.type('confirm', 'long enough');
    await app.submit();
    expect(server.called('POST /v1/auth:setup')[0].body).toMatchObject({
      serverName: 'Den',
      username: 'aaron',
      password: 'long enough',
    });

    app.type('tmdbApiKey', 'key');
    await app.submit();
    expect(server.called('PATCH /v1/settings')[0].query.get('updateMask')).toBe('tmdbApiKey');

    app.type('storagePath', '/media/films');
    await app.submit();
    expect(app.page.textContent).toContain('is inside a library');
    expect(app.field('storagePath').getAttribute('aria-invalid')).toBe('true');
    app.type('storagePath', '/media/cache');
    await app.submit();
    expect(server.called('POST /v1/storageLocations')[1].query.get('id')).toBe('media');

    app.type('libraryName', 'TV Shows');
    app.type('directory', '/media/tv');
    await app.submit();
    expect(server.called('POST /v1/libraries/tv-shows:scan')).toHaveLength(1);
    expect(app.url()).toBe('/');
    expect(app.page.querySelector('h1')?.textContent).toContain('Home');
  });

  it('makes resource IDs from names', () => {
    expect(slug('TV Shows', 'x')).toBe('tv-shows');
    expect(slug("  Kids' Films! ", 'x')).toBe('kids-films');
    expect(slug('Видео', 'library')).toBe('library');
    expect(slug('___', 'library')).toBe('library');
  });

  it('only redirects within the app', () => {
    expect(safeRedirect('/movies')).toBe('/movies');
    for (const bad of [undefined, 'https://example.com', '//example.com']) {
      expect(safeRedirect(bad)).toBe('/');
    }
  });
});
