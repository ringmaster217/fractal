import { DialogRef } from '@angular/cdk/dialog';
import { Component, DestroyRef, inject, signal } from '@angular/core';
import { anyUnpack } from '@bufbuild/protobuf/wkt';
import { Export_State as State, ExportSchema } from '@gen/fractal/v1/export_pb';
import { OperationSchema } from '@gen/fractal/v1/operation_pb';
import { ListUsersResponseSchema, type User } from '@gen/fractal/v1/user_pb';

import { ApiClient } from '../../core/api/client';
import { errorMessage } from '../../core/api/errors';
import { finished } from '../../core/api/operations';
import { DialogFrame } from '../../shared/dialog';
import { Toggle } from '../../shared/toggle';
import { SCOPES } from './transfer-data';
import { displayNameOf } from './user-data';

/** Makes an export; closes with true once there is something new to list. */
@Component({
  selector: 'app-export-dialog',
  imports: [DialogFrame, Toggle],
  template: `
    <app-dialog-frame title="New export">
      <form id="export-form" class="flex flex-col gap-4" (submit)="save($event)">
        @if (error()) {
          <p class="field-error" role="alert">{{ error() }}</p>
        }
        <fieldset class="grid grid-cols-2 gap-x-4 gap-y-1.5">
          <legend class="field-label mb-1.5">What to include</legend>
          @for (s of scopes; track s.value) {
            <label class="flex items-center gap-2 text-xs">
              <input type="checkbox" class="accent-accent" name="scope" [value]="s.value" checked />
              {{ s.label }}
            </label>
          }
        </fieldset>
        @if (users().length > 1) {
          <fieldset class="flex flex-col gap-1.5">
            <legend class="field-label mb-1.5">Users and watch history of</legend>
            @for (u of users(); track u.id) {
              <label class="flex items-center gap-2 text-xs">
                <input type="checkbox" class="accent-accent" name="user" [value]="u.id" />
                {{ name(u) }}
              </label>
            }
            <p class="field-hint">Tick none for everyone’s.</p>
          </fieldset>
        }
        <app-toggle [checked]="credentials()" (checkedChange)="credentials.set($event)">
          Include passwords and keys
        </app-toggle>
        @if (credentials()) {
          <p class="text-xs text-warn">
            The archive will hold password and key hashes and the TMDB key. Keep it somewhere safe.
          </p>
        }
      </form>
      <ng-container actions>
        <button type="button" class="btn" (click)="ref.close()">Close</button>
        <button type="submit" form="export-form" class="btn btn-primary" [disabled]="busy()">
          {{ busy() ? 'Exporting…' : 'Export' }}
        </button>
      </ng-container>
    </app-dialog-frame>
  `,
})
export class ExportDialog {
  private readonly api = inject(ApiClient);
  protected readonly ref = inject<DialogRef<boolean>>(DialogRef);

  protected readonly scopes = SCOPES;
  protected readonly name = displayNameOf;
  protected readonly users = signal<User[]>([]);
  protected readonly credentials = signal(false);
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  private closed = false;

  constructor() {
    inject(DestroyRef).onDestroy(() => (this.closed = true));
    this.api
      .get(ListUsersResponseSchema, '/v1/users', {
        query: { pageSize: 500, orderBy: 'username' },
      })
      .then((response) => this.users.set(response.users))
      .catch((error: unknown) => this.error.set(errorMessage(error)));
  }

  protected async save(event: Event): Promise<void> {
    event.preventDefault();
    const form = new FormData(event.target as HTMLFormElement);
    const scopes = form.getAll('scope').map(Number);
    this.error.set('');
    if (!scopes.length) {
      this.error.set('Tick at least one thing to include.');
      return;
    }
    this.busy.set(true);
    try {
      const started = await this.api.post(OperationSchema, '/v1/exports', {
        schema: ExportSchema,
        value: {
          scopes,
          userIds: form.getAll('user').map(String),
          includeCredentials: this.credentials(),
        },
      });
      const done = await finished(this.api, started, () => this.closed);
      if (!done) {
        return;
      }
      const made =
        done.result.case === 'response' ? anyUnpack(done.result.value, ExportSchema) : undefined;
      if (done.result.case === 'error') {
        this.error.set(done.result.value.message);
      } else if (made?.state === State.FAILED) {
        this.error.set(made.error?.message ?? 'The export failed.');
      } else {
        this.ref.close(true);
      }
    } catch (error) {
      this.error.set(errorMessage(error));
    } finally {
      this.busy.set(false);
    }
  }
}
