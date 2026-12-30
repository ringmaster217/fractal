import { DialogRef } from '@angular/cdk/dialog';
import { Component, inject, signal } from '@angular/core';
import { Role, type User, UserSchema } from '@gen/fractal/v1/user_pb';

import { ApiClient } from '../../core/api/client';
import { ApiError, errorMessage } from '../../core/api/errors';
import { requestId } from '../../core/api/request-id';
import { DialogFrame } from '../../shared/dialog';
import { GIVEN_ROLES, ROLE_NAMES } from './user-data';

/** Adds a user with a first password: the server sends no invitations. */
@Component({
  selector: 'app-add-user-dialog',
  imports: [DialogFrame],
  template: `
    <app-dialog-frame title="Add a user">
      <form id="user-form" class="flex flex-col gap-4" (submit)="save($event)">
        @if (error()) {
          <p class="field-error" role="alert">{{ error() }}</p>
        }
        <label class="field">
          <span class="field-label">Username</span>
          <input class="input" name="username" required autocomplete="off" />
          @if (problem('username'); as p) {
            <span class="field-error">{{ p }}</span>
          }
        </label>
        <label class="field">
          <span class="field-label">Display name</span>
          <input class="input" name="displayName" autocomplete="off" />
          @if (problem('displayName'); as p) {
            <span class="field-error">{{ p }}</span>
          }
        </label>
        <label class="field">
          <span class="field-label">Email</span>
          <input class="input" name="email" type="email" autocomplete="off" />
          @if (problem('email'); as p) {
            <span class="field-error">{{ p }}</span>
          }
        </label>
        <label class="field">
          <span class="field-label">First password</span>
          <input
            class="input"
            name="password"
            type="password"
            required
            autocomplete="new-password"
          />
          <span class="field-hint">Tell it to them. They can change it in their account.</span>
          @if (problem('password'); as p) {
            <span class="field-error">{{ p }}</span>
          }
        </label>
        <label class="field w-48">
          <span class="field-label">Role</span>
          <select class="input" name="role">
            @for (role of roles; track role) {
              <option [value]="role" [selected]="role === member">{{ names[role] }}</option>
            }
          </select>
        </label>
      </form>
      <ng-container actions>
        <button type="button" class="btn" (click)="ref.close()">Cancel</button>
        <button type="submit" form="user-form" class="btn btn-primary" [disabled]="busy()">
          Add
        </button>
      </ng-container>
    </app-dialog-frame>
  `,
})
export class AddUserDialog {
  private readonly api = inject(ApiClient);
  protected readonly ref = inject<DialogRef<User>>(DialogRef);

  protected readonly roles = GIVEN_ROLES;
  protected readonly names = ROLE_NAMES;
  protected readonly member = Role.MEMBER;
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  private readonly failure = signal<ApiError | null>(null);
  /** The same for every try, so that one user is made. */
  private readonly requestId = requestId();

  protected problem(field: string): string | undefined {
    return this.failure()?.violation(field);
  }

  protected async save(event: Event): Promise<void> {
    event.preventDefault();
    const form = new FormData(event.target as HTMLFormElement);
    const text = (name: string) => (form.get(name) as string | null) ?? '';
    this.error.set('');
    this.failure.set(null);
    this.busy.set(true);
    try {
      const user = await this.api.post(
        UserSchema,
        '/v1/users',
        {
          schema: UserSchema,
          value: {
            username: text('username').trim(),
            displayName: text('displayName').trim(),
            email: text('email').trim(),
            password: text('password'),
            role: Number(text('role')),
          },
        },
        { query: { requestId: this.requestId } },
      );
      this.ref.close(user);
    } catch (error) {
      this.failure.set(error instanceof ApiError ? error : null);
      this.error.set(errorMessage(error));
    } finally {
      this.busy.set(false);
    }
  }
}
