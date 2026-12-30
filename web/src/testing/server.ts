import { type EnvironmentProviders, makeEnvironmentProviders, type Provider } from '@angular/core';

import { FETCH } from '../app/core/api/fetch';
import { AUTH_LOCK, QueueLock } from '../app/core/auth/lock';
import { CREDENTIALS_KEY, type Credentials, STORAGE } from '../app/core/auth/tokens';

export class MemoryStorage implements Storage {
  private readonly values = new Map<string, string>();
  get length() {
    return this.values.size;
  }
  clear = () => this.values.clear();
  getItem = (key: string) => this.values.get(key) ?? null;
  key = (index: number) => [...this.values.keys()][index] ?? null;
  removeItem = (key: string) => void this.values.delete(key);
  setItem = (key: string, value: string) => void this.values.set(key, value);
}

export interface Call {
  method: string;
  path: string;
  query: URLSearchParams;
  token: string | null;
  body: unknown;
}

export interface Reply {
  status?: number;
  body?: unknown;
}

type Handler = (call: Call) => Reply | Promise<Reply>;

/** Stands in for the server: answers by "METHOD /path" and records each call. */
export class FakeServer {
  readonly calls: Call[] = [];
  readonly storage = new MemoryStorage();
  private readonly handlers = new Map<string, Handler>();

  on(route: string, reply: Reply | Handler): this {
    this.handlers.set(route, typeof reply === 'function' ? reply : () => reply);
    return this;
  }

  /** The calls made to "METHOD /path". */
  called(route: string): Call[] {
    return this.calls.filter((c) => `${c.method} ${c.path}` === route);
  }

  /** As if a sign-in had happened earlier. */
  signedIn(credentials: Partial<Credentials> = {}): this {
    this.storage.setItem(
      CREDENTIALS_KEY,
      JSON.stringify({
        accessToken: 'access-1',
        refreshToken: 'refresh-1',
        sessionId: 's_1',
        userId: 'u_1',
        expiresAt: Date.now() + 3_600_000,
        ...credentials,
      }),
    );
    return this;
  }

  providers(): (Provider | EnvironmentProviders)[] {
    return [
      makeEnvironmentProviders([
        { provide: STORAGE, useValue: this.storage },
        { provide: AUTH_LOCK, useValue: new QueueLock() },
        { provide: FETCH, useValue: this.fetch },
      ]),
    ];
  }

  private readonly fetch = async (url: string, init: RequestInit): Promise<Response> => {
    const { pathname, searchParams } = new URL(url, 'http://fractal.test');
    const call: Call = {
      method: init.method ?? 'GET',
      path: pathname,
      query: searchParams,
      token: new Headers(init.headers).get('Authorization')?.replace('Bearer ', '') ?? null,
      body: typeof init.body === 'string' ? (JSON.parse(init.body) as unknown) : undefined,
    };
    this.calls.push(call);
    const handler = this.handlers.get(`${call.method} ${call.path}`);
    if (!handler) {
      return reply(404, error(404, 'NOT_FOUND', `no handler for ${call.method} ${call.path}`));
    }
    const { status = 200, body = {} } = await handler(call);
    return reply(status, body);
  };
}

function reply(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), { status });
}

/** The body of an error response. */
export function error(code: number, status: string, message: string, field?: string): unknown {
  const details = field
    ? [
        {
          '@type': 'type.googleapis.com/google.rpc.BadRequest',
          fieldViolations: [{ field, description: message }],
        },
      ]
    : undefined;
  return { error: { code, status, message, details } };
}

/** A SignInResponse. */
export function session(n: number, permissions: string[] = []) {
  return {
    tokenType: 'Bearer',
    accessToken: `access-${n}`,
    refreshToken: `refresh-${n}`,
    expiresIn: '3600s',
    sessionId: 's_1',
    user: user(permissions),
  };
}

export function user(permissions: string[] = []) {
  return { id: 'u_1', username: 'aaron', displayName: 'Aaron', role: 'OWNER', permissions };
}

export const ALL_PERMISSIONS = [
  'LIBRARY_READ',
  'TRANSCODE_MANAGE',
  'MEDIA_DELETE',
  'METADATA_EDIT',
  'SERVER_MANAGE',
];
