import { Component, computed, effect, inject, input, signal, untracked } from '@angular/core';
import { Router, RouterLink } from '@angular/router';
import { ListLibrariesResponseSchema, type Library } from '@gen/fractal/v1/library_pb';
import { Permission, Role, type User, UserSchema } from '@gen/fractal/v1/user_pb';

import { Auth } from '../../core/auth/auth';
import { ApiClient, url } from '../../core/api/client';
import { ApiError, errorMessage } from '../../core/api/errors';
import { Avatar } from '../../shared/avatar';
import { Dialogs } from '../../shared/dialog';
import { StateTag } from '../../shared/state-tag';
import { Toasts } from '../../shared/toasts';
import { Toggle } from '../../shared/toggle';
import { Loaded } from '../detail/resource';
import { PasswordDialog, type PasswordData } from './password-dialog';
import { UserActions } from './user-actions';
import {
  displayNameOf,
  GIVEN_ROLES,
  type Override,
  overrideOf,
  PERMISSIONS,
  ROLE_NAMES,
  roleHas,
} from './user-data';

type Streams = 'default' | 'unlimited' | 'most';

/** What the form holds. */
interface Draft {
  username: string;
  displayName: string;
  email: string;
  role: Role;
  overrides: Map<Permission, Override>;
  /** Whether only some libraries may be seen. */
  limited: boolean;
  libraries: Set<string>;
  streams: Streams;
  most: number;
}

function draftOf(user: User): Draft {
  const limit = user.maxConcurrentStreams;
  return {
    username: user.username,
    displayName: user.displayName,
    email: user.email,
    role: user.role,
    overrides: new Map(
      PERMISSIONS.map((p) => [p.value, overrideOf(user.permissionOverrides, p.value)]),
    ),
    limited: user.libraryIds.length > 0,
    libraries: new Set(user.libraryIds),
    streams: limit === 0 ? 'default' : limit < 0 ? 'unlimited' : 'most',
    most: limit > 0 ? limit : 2,
  };
}

/** One user: their account, permissions, libraries and stream limit. */
@Component({
  selector: 'app-user-page',
  imports: [Avatar, RouterLink, StateTag, Toggle],
  templateUrl: './user-page.html',
})
export class UserPage {
  private readonly api = inject(ApiClient);
  private readonly auth = inject(Auth);
  private readonly dialogs = inject(Dialogs);
  private readonly toasts = inject(Toasts);
  private readonly router = inject(Router);
  private readonly actions = new UserActions();

  /** From the route. */
  readonly user = input.required<string>();

  protected readonly data = new Loaded<User>();
  protected readonly libraries = signal<Library[]>([]);
  protected readonly draft = signal<Draft | null>(null);
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  /** Someone else changed the user while this form was open. */
  protected readonly stale = signal(false);
  private readonly failure = signal<ApiError | null>(null);

  protected readonly permissions = PERMISSIONS;
  protected readonly roles = GIVEN_ROLES;
  protected readonly names = ROLE_NAMES;
  protected readonly name = displayNameOf;
  protected readonly holds = roleHas;

  protected readonly owner = computed(() => this.data.value()?.role === Role.OWNER);
  protected readonly self = computed(() => this.data.value()?.id === this.auth.user()?.id);

  constructor() {
    effect(() => {
      this.user();
      untracked(() => {
        this.data.clear();
        this.draft.set(null);
        void this.load();
      });
    });
    void this.loadLibraries();
  }

  protected async load(): Promise<void> {
    const id = this.user();
    this.error.set('');
    this.failure.set(null);
    this.stale.set(false);
    await this.data.load(
      () => this.api.get(UserSchema, url`/v1/users/${id}`),
      'There is no such user.',
    );
    const user = this.data.value();
    this.draft.set(user ? draftOf(user) : null);
  }

  private async loadLibraries(): Promise<void> {
    try {
      const response = await this.api.get(ListLibrariesResponseSchema, '/v1/libraries', {
        query: { pageSize: 500, orderBy: 'displayName' },
      });
      this.libraries.set(response.libraries);
    } catch (error) {
      this.toasts.show(errorMessage(error), 'error');
    }
  }

  protected problem(field: string): string | undefined {
    return this.failure()?.violation(field);
  }

  protected set(change: Partial<Draft>): void {
    this.draft.update((draft) => draft && { ...draft, ...change });
  }

  protected override(permission: Permission, value: string): void {
    this.set({
      overrides: new Map(this.draft()!.overrides).set(permission, value as Override),
    });
  }

  protected see(id: string, seen: boolean): void {
    const libraries = new Set(this.draft()!.libraries);
    if (seen) {
      libraries.add(id);
    } else {
      libraries.delete(id);
    }
    this.set({ libraries });
  }

  /** The fields that differ from what the server said. */
  private changes(): { value: Record<string, unknown>; mask: string[] } {
    const user = this.data.value()!;
    const draft = this.draft()!;
    const was = draftOf(user);
    const value: Record<string, unknown> = {};
    for (const field of ['username', 'displayName', 'email'] as const) {
      if (draft[field].trim() !== was[field]) {
        value[field] = draft[field].trim();
      }
    }
    if (draft.role !== was.role) {
      value['role'] = draft.role;
    }
    if (PERMISSIONS.some((p) => draft.overrides.get(p.value) !== was.overrides.get(p.value))) {
      value['permissionOverrides'] = PERMISSIONS.flatMap((p) => {
        const sign = draft.overrides.get(p.value);
        return sign ? [`${sign}${Permission[p.value]}`] : [];
      });
    }
    const libraries = draft.limited ? [...draft.libraries].sort() : [];
    if (libraries.join() !== [...user.libraryIds].sort().join()) {
      value['libraryIds'] = libraries;
    }
    const limit = { default: 0, unlimited: -1, most: draft.most }[draft.streams];
    if (limit !== user.maxConcurrentStreams) {
      value['maxConcurrentStreams'] = limit;
    }
    return { value, mask: Object.keys(value) };
  }

  protected unchanged(): boolean {
    return this.changes().mask.length === 0;
  }

  /** An empty list would let the user see every library. */
  protected noLibrary(): boolean {
    const draft = this.draft()!;
    return draft.limited && draft.libraries.size === 0;
  }

  protected async save(event: Event): Promise<void> {
    event.preventDefault();
    const user = this.data.value()!;
    const { value, mask } = this.changes();
    if (!mask.length || this.noLibrary()) {
      return;
    }
    this.error.set('');
    this.failure.set(null);
    this.stale.set(false);
    this.busy.set(true);
    try {
      const saved = await this.api.patch(
        UserSchema,
        url`/v1/users/${user.id}`,
        { ...value, etag: user.etag },
        mask,
      );
      this.data.value.set(saved);
      this.draft.set(draftOf(saved));
      this.toasts.show('Saved.', 'success');
      if (this.self()) {
        this.toasts.show('Reload the page to see what your own changes allow.');
      }
    } catch (error) {
      this.failure.set(error instanceof ApiError ? error : null);
      if (error instanceof ApiError && error.status === 'ABORTED') {
        this.stale.set(true);
      } else {
        this.error.set(errorMessage(error));
      }
    } finally {
      this.busy.set(false);
    }
  }

  protected setPassword(): void {
    this.dialogs
      .open<boolean, PasswordData>(PasswordDialog, { user: this.data.value()!, self: this.self() })
      .closed.subscribe((done) => {
        if (done) {
          this.toasts.show('Password set.', 'success');
          void this.load();
        }
      });
  }

  /** Only the owner sets the owner's password. */
  protected mayNotSetPassword(): boolean {
    return this.owner() && !this.self();
  }

  protected async toggle(): Promise<void> {
    if (await this.actions.toggle(this.data.value()!)) {
      await this.load();
    }
  }

  protected async remove(): Promise<void> {
    if (await this.actions.remove(this.data.value()!)) {
      await this.router.navigateByUrl('/admin/users');
    }
  }
}
