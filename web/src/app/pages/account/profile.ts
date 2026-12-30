import { Component, computed, effect, inject, signal, untracked } from '@angular/core';
import { SetUserAvatarRequestSchema, type User, UserSchema } from '@gen/fractal/v1/user_pb';

import { ApiClient } from '../../core/api/client';
import { ApiError, errorMessage } from '../../core/api/errors';
import { Auth } from '../../core/auth/auth';
import { Avatar } from '../../shared/avatar';
import { Dialogs } from '../../shared/dialog';
import { Toasts } from '../../shared/toasts';
import { type PasswordData, PasswordDialog } from '../admin/password-dialog';
import { displayNameOf, ROLE_NAMES } from '../admin/user-data';

/** One's picture, names and password. */
@Component({
  selector: 'app-account-profile',
  imports: [Avatar],
  template: `
    @if (user(); as me) {
      <div class="flex max-w-md flex-col gap-6">
        <section aria-labelledby="picture-heading" class="flex items-center gap-4">
          <h2 id="picture-heading" class="sr-only">Picture</h2>
          <app-avatar [name]="name()" [image]="me.avatar" [size]="64" />
          <label class="btn cursor-pointer focus-within:outline-2 focus-within:outline-accent-fg">
            {{ me.avatar ? 'Change picture' : 'Add a picture' }}
            <input
              type="file"
              name="avatar"
              class="sr-only"
              accept="image/jpeg,image/png,image/webp,image/gif"
              (change)="picture($event)"
            />
          </label>
          @if (me.avatar) {
            <button type="button" class="btn btn-ghost" (click)="setAvatar()">Remove</button>
          }
        </section>

        <form class="flex flex-col gap-4" (submit)="save($event)">
          @if (error()) {
            <p class="field-error" role="alert">{{ error() }}</p>
          }
          <dl class="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1 text-xs">
            <dt class="text-muted">Username</dt>
            <dd>{{ me.username }}</dd>
            <dt class="text-muted">Role</dt>
            <dd>{{ role() }}</dd>
          </dl>
          <label class="field">
            <span class="field-label">Display name</span>
            <input class="input" name="displayName" [value]="me.displayName" />
            @if (problem('displayName'); as p) {
              <span class="field-error">{{ p }}</span>
            }
          </label>
          <label class="field">
            <span class="field-label">Email</span>
            <input class="input" name="email" type="email" [value]="me.email" />
            @if (problem('email'); as p) {
              <span class="field-error">{{ p }}</span>
            }
          </label>
          <div class="flex gap-2">
            <button type="submit" class="btn btn-primary" [disabled]="busy()">Save</button>
            <button type="button" class="btn" (click)="password(me)">Change password</button>
          </div>
        </form>
      </div>
    }
  `,
})
export class Profile {
  private readonly api = inject(ApiClient);
  private readonly auth = inject(Auth);
  private readonly dialogs = inject(Dialogs);
  private readonly toasts = inject(Toasts);

  protected readonly user = this.auth.user;
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  private readonly failure = signal<ApiError | null>(null);

  protected readonly name = computed(() => {
    const me = this.user();
    return me ? displayNameOf(me) : '';
  });
  protected readonly role = computed(() => {
    const me = this.user();
    return me ? ROLE_NAMES[me.role] : '';
  });

  constructor() {
    const id = computed(() => this.user()?.id);
    effect(() => {
      id();
      untracked(() => void this.read());
    });
  }

  protected problem(field: string): string | undefined {
    return this.failure()?.violation(field);
  }

  protected async save(event: Event): Promise<void> {
    event.preventDefault();
    const form = new FormData(event.target as HTMLFormElement);
    const me = this.user()!;
    const value = {
      displayName: ((form.get('displayName') as string | null) ?? '').trim(),
      email: ((form.get('email') as string | null) ?? '').trim(),
    };
    const mask = (['displayName', 'email'] as const).filter((key) => value[key] !== me[key]);
    if (!mask.length) {
      return;
    }
    this.error.set('');
    this.failure.set(null);
    this.busy.set(true);
    try {
      this.auth.update(
        await this.api.patch(UserSchema, '/v1/users/me', { ...value, etag: me.etag }, [...mask]),
      );
      this.toasts.show('Saved.', 'success');
    } catch (error) {
      this.failure.set(error instanceof ApiError ? error : null);
      if (error instanceof ApiError && error.status === 'ABORTED') {
        await this.read();
        this.error.set('Your account was changed elsewhere. Check what is here and save again.');
      } else {
        this.error.set(errorMessage(error));
      }
    } finally {
      this.busy.set(false);
    }
  }

  protected async picture(event: Event): Promise<void> {
    const input = event.target as HTMLInputElement;
    const file = input.files?.[0];
    input.value = '';
    if (file) {
      await this.setAvatar(new Uint8Array(await file.arrayBuffer()));
    }
  }

  /** With nothing, removes the picture. */
  protected async setAvatar(content?: Uint8Array): Promise<void> {
    try {
      this.auth.update(
        await this.api.post(UserSchema, '/v1/users/me:setAvatar', {
          schema: SetUserAvatarRequestSchema,
          value: { content },
        }),
      );
    } catch (error) {
      const bad = error instanceof ApiError ? error.violation('content') : undefined;
      this.toasts.show(bad ?? errorMessage(error), 'error');
    }
  }

  protected password(user: User): void {
    this.dialogs
      .open<boolean, PasswordData>(PasswordDialog, { user, self: true })
      .closed.subscribe((changed) => {
        if (changed) {
          this.toasts.show('Password changed. Your other devices were signed out.', 'success');
          void this.read();
        }
      });
  }

  /** The account as it is now: the etag changes with every change. */
  private async read(): Promise<void> {
    try {
      this.auth.update(await this.api.get(UserSchema, '/v1/users/me'));
    } catch {
      // What was read before is still there.
    }
  }
}
