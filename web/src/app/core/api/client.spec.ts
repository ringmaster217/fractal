import { TestBed } from '@angular/core/testing';
import { LibrarySchema } from '@gen/fractal/v1/library_pb';
import { UserSchema } from '@gen/fractal/v1/user_pb';

import { error, FakeServer, session, user } from '../../../testing/server';
import { AUTH_LOCK } from '../auth/lock';
import { STORAGE, Tokens } from '../auth/tokens';
import { ApiClient, url } from './client';
import { ApiError } from './errors';

describe('ApiClient', () => {
  let server: FakeServer;

  beforeEach(() => {
    server = new FakeServer().signedIn();
    TestBed.configureTestingModule({ providers: server.providers() });
  });

  const api = () => TestBed.inject(ApiClient);

  it('sends the access token and decodes the message', async () => {
    server.on('GET /v1/users/me', { body: { ...user(['LIBRARY_READ']), unknown: 1 } });
    const me = await api().get(UserSchema, '/v1/users/me');
    expect(me.username).toBe('aaron');
    expect(server.calls[0].token).toBe('access-1');
  });

  it('refreshes once for requests that fail together, and repeats them', async () => {
    server.on('GET /v1/users/me', (call) =>
      call.token === 'access-2'
        ? { body: user() }
        : { status: 401, body: error(401, 'UNAUTHENTICATED', 'expired') },
    );
    server.on('POST /v1/auth:refresh', { body: session(2) });
    await Promise.all([
      api().get(UserSchema, '/v1/users/me'),
      api().get(UserSchema, '/v1/users/me'),
      api().get(UserSchema, '/v1/users/me'),
    ]);
    expect(server.called('POST /v1/auth:refresh')).toHaveLength(1);
    expect(server.called('POST /v1/auth:refresh')[0].body).toEqual({ refreshToken: 'refresh-1' });
    expect(TestBed.inject(Tokens).credentials()?.refreshToken).toBe('refresh-2');
  });

  it('refreshes an expired token before using it', async () => {
    server.signedIn({ expiresAt: Date.now() - 1 });
    server.on('POST /v1/auth:refresh', { body: session(2) });
    server.on('GET /v1/users/me', { body: user() });
    await api().get(UserSchema, '/v1/users/me');
    expect(server.called('GET /v1/users/me').map((c) => c.token)).toEqual(['access-2']);
  });

  it('uses the token another tab fetched instead of refreshing again', async () => {
    const tokens = TestBed.inject(Tokens);
    server.signedIn({ accessToken: 'access-9', refreshToken: 'refresh-9' });
    expect(await tokens.refresh('access-1')).toBe('access-9');
    expect(server.calls).toHaveLength(0);
  });

  it('knows another tab refreshed even if the access token reads the same', async () => {
    server.signedIn({ expiresAt: 0 });
    const lock = TestBed.inject(AUTH_LOCK);
    let free!: () => void;
    void lock.run(() => new Promise<void>((resolve) => (free = resolve)));
    const waiting = TestBed.inject(Tokens).accessToken();
    await new Promise((resolve) => setTimeout(resolve));
    server.signedIn({ refreshToken: 'refresh-2' });
    free();
    expect(await waiting).toBe('access-1');
    expect(server.calls).toHaveLength(0);
  });

  it('signs out when the refresh token is refused', async () => {
    server.on('GET /v1/users/me', { status: 401, body: error(401, 'UNAUTHENTICATED', 'expired') });
    server.on('POST /v1/auth:refresh', {
      status: 401,
      body: error(401, 'UNAUTHENTICATED', 'revoked'),
    });
    await expect(api().get(UserSchema, '/v1/users/me')).rejects.toMatchObject({ httpStatus: 401 });
    expect(TestBed.inject(Tokens).credentials()).toBeNull();
    expect(TestBed.inject(STORAGE).length).toBe(0);
  });

  it('keeps the session when the server cannot say', async () => {
    server.signedIn({ expiresAt: 0 });
    server.on('POST /v1/auth:refresh', {
      status: 503,
      body: error(503, 'UNAVAILABLE', 'starting'),
    });
    await expect(api().get(UserSchema, '/v1/users/me')).rejects.toMatchObject({ httpStatus: 503 });
    expect(TestBed.inject(Tokens).credentials()).not.toBeNull();
  });

  it('reports the server’s errors with their fields', async () => {
    server.on('POST /v1/libraries', {
      status: 400,
      body: error(400, 'INVALID_ARGUMENT', 'is not a folder', 'library.directories'),
    });
    const failure = await api()
      .post(LibrarySchema, '/v1/libraries', {
        schema: LibrarySchema,
        value: { displayName: 'Films', enabled: true },
      })
      .catch((e: unknown) => e);
    expect(failure).toBeInstanceOf(ApiError);
    expect((failure as ApiError).violation('directories')).toBe('is not a folder');
    expect((failure as ApiError).violation('path')).toBeUndefined();
    expect(server.calls[0].body).toEqual({ displayName: 'Films', enabled: true });
  });

  it('names the changed fields of a patch', async () => {
    server.on('PATCH /v1/libraries/films', { body: {} });
    await api().patch(LibrarySchema, '/v1/libraries/films', { enabled: false }, ['enabled'], {
      query: { validateOnly: undefined },
    });
    expect(server.calls[0].query.toString()).toBe('updateMask=enabled');
  });

  it('escapes data in paths', () => {
    expect(url`/v1/users/${'a/b?c'}`).toBe('/v1/users/a%2Fb%3Fc');
  });
});
