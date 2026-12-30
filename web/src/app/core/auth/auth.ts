import { computed, inject, Injectable, signal } from '@angular/core';
import { type MessageInitShape } from '@bufbuild/protobuf';
import { EmptySchema } from '@bufbuild/protobuf/wkt';
import {
  SetupRequestSchema,
  SignInRequestSchema,
  SignInResponseSchema,
} from '@gen/fractal/v1/auth_pb';
import { Permission, type User, UserSchema } from '@gen/fractal/v1/user_pb';

import { ApiClient } from '../api/client';
import { device } from './device';
import { STORAGE, Tokens } from './tokens';

/** Who is signed in, and what they may do. */
@Injectable({ providedIn: 'root' })
export class Auth {
  private readonly api = inject(ApiClient);
  private readonly tokens = inject(Tokens);
  private readonly storage = inject(STORAGE);

  private readonly loaded = signal<User | null>(null);

  readonly signedIn = computed(() => this.tokens.credentials() !== null);
  /** The signed-in user, once loaded. */
  readonly user = computed(() => (this.signedIn() ? this.loaded() : null));

  private loading?: Promise<User>;

  async signIn(username: string, password: string): Promise<void> {
    const response = await this.api.post(
      SignInResponseSchema,
      '/v1/auth:signIn',
      {
        schema: SignInRequestSchema,
        value: { username, password, ...device(this.storage) },
      },
      { auth: false },
    );
    await this.tokens.signedIn(response);
    this.loaded.set(response.user ?? null);
  }

  /** Creates the owner of a new server and signs in as them. */
  async setup(owner: MessageInitShape<typeof SetupRequestSchema>): Promise<void> {
    const response = await this.api.post(
      SignInResponseSchema,
      '/v1/auth:setup',
      { schema: SetupRequestSchema, value: { ...owner, ...device(this.storage) } },
      { auth: false },
    );
    await this.tokens.signedIn(response);
    this.loaded.set(response.user ?? null);
  }

  /** Signs out here, telling the server if it can be reached. */
  async signOut(): Promise<void> {
    // Signing out must not fail, and takes the token before it is forgotten.
    await this.tokens.signOut(async (token) => {
      try {
        await this.api.post(EmptySchema, '/v1/auth:signOut', undefined, {
          auth: false,
          token,
        });
      } catch {
        // The session expires by itself.
      }
    });
    this.loaded.set(null);
  }

  /** The signed-in user, from the server the first time. */
  loadUser(): Promise<User> {
    const current = this.loaded();
    if (current && current.id === this.tokens.credentials()?.userId) {
      return Promise.resolve(current);
    }
    this.loading ??= this.api
      .get(UserSchema, '/v1/users/me')
      .then((user) => {
        this.loaded.set(user);
        return user;
      })
      .finally(() => (this.loading = undefined));
    return this.loading;
  }

  /** Takes in the signed-in user as the server has just answered with them. */
  update(user: User): void {
    if (user.id === this.tokens.credentials()?.userId) {
      this.loaded.set(user);
    }
  }

  can(permission: Permission): boolean {
    return this.user()?.permissions.includes(permission) ?? false;
  }
}
