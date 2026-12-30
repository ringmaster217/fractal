import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { Component, inject, signal } from '@angular/core';
import { ChangePasswordRequestSchema, type User, UserSchema } from '@gen/fractal/v1/user_pb';

import { ApiClient, url } from '../../core/api/client';
import { ApiError, errorMessage } from '../../core/api/errors';
import { DialogFrame } from '../../shared/dialog';
import { displayNameOf } from './user-data';

export interface PasswordData {
  user: User;
  /** Changing one's own takes the current password. */
  self: boolean;
}

/** Sets a user's password. */
@Component({
  selector: 'app-password-dialog',
  imports: [DialogFrame],
  template: `
    <app-dialog-frame [title]="title">
      <form id="password-form" class="flex flex-col gap-4" (submit)="save($event)">
        @if (error()) {
          <p class="field-error" role="alert">{{ error() }}</p>
        }
        <p class="text-xs text-muted">
          {{
            data.self
              ? 'Your other devices will be signed out.'
              : 'Every device they are signed in on will be signed out.'
          }}
        </p>
        @if (data.self) {
          <label class="field">
            <span class="field-label">Current password</span>
            <input
              class="input"
              name="currentPassword"
              type="password"
              required
              autocomplete="current-password"
            />
            @if (problem('currentPassword'); as p) {
              <span class="field-error">{{ p }}</span>
            }
          </label>
        }
        <label class="field">
          <span class="field-label">New password</span>
          <input
            class="input"
            name="newPassword"
            type="password"
            required
            autocomplete="new-password"
          />
          @if (problem('newPassword'); as p) {
            <span class="field-error">{{ p }}</span>
          }
        </label>
      </form>
      <ng-container actions>
        <button type="button" class="btn" (click)="ref.close()">Cancel</button>
        <button type="submit" form="password-form" class="btn btn-primary" [disabled]="busy()">
          Set password
        </button>
      </ng-container>
    </app-dialog-frame>
  `,
})
export class PasswordDialog {
  private readonly api = inject(ApiClient);
  protected readonly ref = inject<DialogRef<boolean>>(DialogRef);
  protected readonly data = inject<PasswordData>(DIALOG_DATA);

  protected readonly title = this.data.self
    ? 'Change your password'
    : `New password for ${displayNameOf(this.data.user)}`;
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  private readonly failure = signal<ApiError | null>(null);

  protected problem(field: string): string | undefined {
    return this.failure()?.violation(field);
  }

  protected async save(event: Event): Promise<void> {
    event.preventDefault();
    const form = new FormData(event.target as HTMLFormElement);
    this.error.set('');
    this.failure.set(null);
    this.busy.set(true);
    try {
      await this.api.post(UserSchema, url`/v1/users/${this.data.user.id}:changePassword`, {
        schema: ChangePasswordRequestSchema,
        value: {
          currentPassword: (form.get('currentPassword') as string | null) ?? '',
          newPassword: (form.get('newPassword') as string | null) ?? '',
        },
      });
      this.ref.close(true);
    } catch (error) {
      this.failure.set(error instanceof ApiError ? error : null);
      this.error.set(errorMessage(error));
    } finally {
      this.busy.set(false);
    }
  }
}
