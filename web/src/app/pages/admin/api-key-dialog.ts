import { DialogRef } from '@angular/cdk/dialog';
import { Component, inject, signal } from '@angular/core';
import { timestampFromDate } from '@bufbuild/protobuf/wkt';
import { type ApiKey, ApiKeySchema, type Permission } from '@gen/fractal/v1/user_pb';

import { Auth } from '../../core/auth/auth';
import { ApiClient } from '../../core/api/client';
import { ApiError, errorMessage } from '../../core/api/errors';
import { CopyField } from '../../shared/copy-field';
import { DialogFrame } from '../../shared/dialog';
import { PERMISSIONS } from './user-data';

const DAY_MS = 86_400_000;

/**
 * Makes an API key and shows its secret, which the server never says again.
 * Closed with the key once one was made.
 */
@Component({
  selector: 'app-api-key-dialog',
  imports: [CopyField, DialogFrame],
  template: `
    <app-dialog-frame [title]="made() ? 'Your new API key' : 'New API key'">
      @if (made(); as key) {
        <div class="flex flex-col gap-3">
          <p class="text-xs text-warn" role="status">Copy the secret now. It is not shown again.</p>
          <app-copy-field label="Secret" [value]="key.secret" />
        </div>
      } @else {
        <form id="key-form" class="flex flex-col gap-4" (submit)="save($event)">
          @if (error()) {
            <p class="field-error" role="alert">{{ error() }}</p>
          }
          <label class="field">
            <span class="field-label">Name</span>
            <input class="input" name="displayName" required autocomplete="off" />
            <span class="field-hint">What it is for, such as the program that uses it.</span>
            @if (problem('displayName'); as p) {
              <span class="field-error">{{ p }}</span>
            }
          </label>
          <fieldset class="flex flex-col gap-1.5">
            <legend class="field-label mb-1.5">Limit to</legend>
            @for (p of permissions; track p.value) {
              <label class="flex items-center gap-2 text-xs">
                <input type="checkbox" class="accent-accent" name="permission" [value]="p.value" />
                {{ p.label }}
              </label>
            }
            <p class="field-hint">Tick none to allow everything you may do.</p>
          </fieldset>
          <label class="field w-48">
            <span class="field-label">Expires</span>
            <select class="input" name="days">
              <option value="">Never</option>
              <option value="30">In 30 days</option>
              <option value="90">In 90 days</option>
              <option value="365">In a year</option>
            </select>
          </label>
        </form>
      }
      <ng-container actions>
        @if (made()) {
          <button type="button" class="btn btn-primary" (click)="ref.close(made()!)">Done</button>
        } @else {
          <button type="button" class="btn" (click)="ref.close()">Cancel</button>
          <button type="submit" form="key-form" class="btn btn-primary" [disabled]="busy()">
            Create
          </button>
        }
      </ng-container>
    </app-dialog-frame>
  `,
})
export class ApiKeyDialog {
  private readonly api = inject(ApiClient);
  private readonly auth = inject(Auth);
  protected readonly ref = inject<DialogRef<ApiKey>>(DialogRef);

  /** A key may hold only what its maker does. */
  protected readonly permissions = PERMISSIONS.filter((p) => this.auth.can(p.value));
  protected readonly made = signal<ApiKey | null>(null);
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  private readonly failure = signal<ApiError | null>(null);

  protected problem(field: string): string | undefined {
    return this.failure()?.violation(field);
  }

  protected async save(event: Event): Promise<void> {
    event.preventDefault();
    const form = new FormData(event.target as HTMLFormElement);
    const days = Number(form.get('days'));
    this.error.set('');
    this.failure.set(null);
    this.busy.set(true);
    try {
      this.made.set(
        await this.api.post(ApiKeySchema, '/v1/users/me/apiKeys', {
          schema: ApiKeySchema,
          value: {
            displayName: ((form.get('displayName') as string | null) ?? '').trim(),
            permissions: form.getAll('permission').map((p) => Number(p) as Permission),
            expireTime: days ? timestampFromDate(new Date(Date.now() + days * DAY_MS)) : undefined,
          },
        }),
      );
    } catch (error) {
      this.failure.set(error instanceof ApiError ? error : null);
      this.error.set(errorMessage(error));
    } finally {
      this.busy.set(false);
    }
  }
}
