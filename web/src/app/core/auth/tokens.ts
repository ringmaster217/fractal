import { inject, Injectable, InjectionToken, signal } from '@angular/core';
import { fromJson, type JsonValue } from '@bufbuild/protobuf';
import { type SignInResponse, SignInResponseSchema } from '@gen/fractal/v1/auth_pb';

import { apiError, unreachable } from '../api/errors';
import { FETCH } from '../api/fetch';
import { AUTH_LOCK } from './lock';

/** Where credentials are kept: localStorage, which all tabs share. */
export const STORAGE = new InjectionToken<Storage>('storage', {
  providedIn: 'root',
  factory: () => window.localStorage,
});

export interface Credentials {
  accessToken: string;
  refreshToken: string;
  sessionId: string;
  userId: string;
  /** When the access token expires, by this machine's clock. */
  expiresAt: number;
}

export const CREDENTIALS_KEY = 'fractal.credentials';

/** An access token this close to expiry is refreshed before use. */
const MARGIN_MS = 60_000;

/**
 * The tokens of the signed-in user. Every tab reads and writes the same ones,
 * and refreshes them under one lock.
 */
@Injectable({ providedIn: 'root' })
export class Tokens {
  private readonly fetch = inject(FETCH);
  private readonly lock = inject(AUTH_LOCK);
  private readonly storage = inject(STORAGE);

  /** The current credentials, or null when signed out. */
  readonly credentials = signal<Credentials | null>(this.read());

  private pending?: Promise<string | null>;

  /** Whether the user asked, in this tab, for the session to end. */
  leaving = false;

  constructor() {
    window.addEventListener('storage', (event) => {
      if (event.key === CREDENTIALS_KEY || event.key === null) {
        this.credentials.set(this.read());
      }
    });
  }

  /** An access token to send, or null when signed out. */
  async accessToken(): Promise<string | null> {
    const current = this.read();
    if (!current) {
      return null;
    }
    if (current.expiresAt - MARGIN_MS > Date.now()) {
      return current.accessToken;
    }
    return this.refresh(current.accessToken);
  }

  /**
   * Replaces an access token that no longer serves. Requests and tabs that ask
   * at the same time share one refresh. Returns null if the session is over;
   * throws if the server cannot say.
   */
  refresh(stale: string): Promise<string | null> {
    const seen = this.read()?.refreshToken;
    this.pending ??= this.lock
      .run(() => this.refreshLocked(stale, seen))
      .finally(() => (this.pending = undefined));
    return this.pending;
  }

  /** Keeps the tokens of a sign-in. */
  signedIn(response: SignInResponse): Promise<void> {
    return this.lock.run(async () => {
      this.write(response);
    });
  }

  /** Forgets the tokens, after running task while they are still to hand. */
  signOut(task: (accessToken: string) => Promise<void>): Promise<void> {
    return this.lock.run(async () => {
      const current = this.read();
      this.leaving = true;
      try {
        if (current) {
          await task(current.accessToken);
        }
      } finally {
        this.clear();
      }
    });
  }

  private async refreshLocked(stale: string, seen?: string): Promise<string | null> {
    const current = this.read();
    if (!current) {
      this.credentials.set(null);
      return null;
    }
    // Another tab may have done it while this one waited. The access token
    // alone does not tell: two issued within a second can be the same.
    const changed = current.accessToken !== stale || current.refreshToken !== seen;
    if (changed && current.expiresAt - MARGIN_MS > Date.now()) {
      this.credentials.set(current);
      return current.accessToken;
    }
    let response: Response;
    try {
      response = await this.fetch('/v1/auth:refresh', {
        method: 'POST',
        body: JSON.stringify({ refreshToken: current.refreshToken }),
        signal: AbortSignal.timeout(20_000),
      });
    } catch {
      throw unreachable();
    }
    if (response.status === 401 || response.status === 400) {
      this.clear();
      return null;
    }
    if (!response.ok) {
      throw await apiError(response);
    }
    const body = (await response.json()) as JsonValue;
    return this.write(fromJson(SignInResponseSchema, body, { ignoreUnknownFields: true }));
  }

  private write(response: SignInResponse): string {
    const credentials: Credentials = {
      accessToken: response.accessToken,
      refreshToken: response.refreshToken,
      sessionId: response.sessionId,
      userId: response.user?.id ?? '',
      expiresAt: Date.now() + Number(response.expiresIn?.seconds ?? 0n) * 1000,
    };
    this.leaving = false;
    this.storage.setItem(CREDENTIALS_KEY, JSON.stringify(credentials));
    this.credentials.set(credentials);
    return credentials.accessToken;
  }

  private clear(): void {
    this.storage.removeItem(CREDENTIALS_KEY);
    this.credentials.set(null);
  }

  private read(): Credentials | null {
    try {
      const stored = this.storage.getItem(CREDENTIALS_KEY);
      return stored ? (JSON.parse(stored) as Credentials) : null;
    } catch {
      return null;
    }
  }
}
