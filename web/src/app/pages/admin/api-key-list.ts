import { DatePipe } from '@angular/common';
import { Component, effect, inject, input, untracked } from '@angular/core';
import { timestampDate, type Timestamp } from '@bufbuild/protobuf/wkt';
import { type ApiKey, ListApiKeysResponseSchema } from '@gen/fractal/v1/user_pb';

import { ApiClient, url } from '../../core/api/client';
import { errorMessage } from '../../core/api/errors';
import { Dialogs } from '../../shared/dialog';
import { relativeTime } from '../../shared/format';
import { StateTag } from '../../shared/state-tag';
import { Toasts } from '../../shared/toasts';
import { Loaded } from '../detail/resource';
import { ApiKeyDialog } from './api-key-dialog';
import { permissionLabel } from './user-data';

/** The API keys of one user. */
@Component({
  selector: 'app-api-key-list',
  imports: [DatePipe, StateTag],
  template: `
    <div class="flex items-center justify-between gap-3 px-5 py-3">
      @if (own()) {
        <p class="text-[11px] text-muted">
          A key lets a program act as you. Its secret is shown once, when it is made.
        </p>
        <button type="button" class="btn btn-primary" (click)="add()">New API key</button>
      } @else {
        <p class="text-[11px] text-muted">
          Keys are made by their own user. You can delete them here.
        </p>
      }
    </div>

    @if (data.error()) {
      <div class="px-5" role="alert">
        <p class="field-error">{{ data.error() }}</p>
        <button type="button" class="btn mt-2" (click)="load()">Try again</button>
      </div>
    } @else if (data.value(); as keys) {
      @if (keys.length) {
        <div class="overflow-x-auto">
          <table class="table">
            <thead>
              <tr>
                <th scope="col">Name</th>
                <th scope="col">Starts with</th>
                <th scope="col">May</th>
                <th scope="col">Created</th>
                <th scope="col">Last used</th>
                <th scope="col">Expires</th>
                <th scope="col"><span class="sr-only">Actions</span></th>
              </tr>
            </thead>
            <tbody>
              @for (key of keys; track key.id) {
                <tr data-testid="api-key">
                  <td class="font-medium">{{ key.displayName }}</td>
                  <td class="font-mono text-[11px]">{{ key.prefix }}…</td>
                  <td class="text-muted">{{ may(key) }}</td>
                  <td class="whitespace-nowrap text-muted">
                    {{ date(key.createTime) | date: 'mediumDate' }}
                  </td>
                  <td class="whitespace-nowrap text-muted">
                    {{ key.lastUsedTime ? ago(date(key.lastUsedTime)!) : 'Never' }}
                  </td>
                  <td class="whitespace-nowrap text-muted">
                    @if (expired(key)) {
                      <app-state-tag state="EXPIRED" tone="warn" />
                    } @else {
                      {{ key.expireTime ? (date(key.expireTime) | date: 'mediumDate') : 'Never' }}
                    }
                  </td>
                  <td class="text-right">
                    <button
                      type="button"
                      class="btn btn-danger"
                      [attr.aria-label]="'Delete ' + key.displayName"
                      (click)="remove(key)"
                    >
                      Delete
                    </button>
                  </td>
                </tr>
              }
            </tbody>
          </table>
        </div>
      } @else {
        <p class="p-10 text-center text-muted">No API keys.</p>
      }
    } @else {
      <p class="px-5 text-muted" role="status">Loading…</p>
    }
  `,
})
export class ApiKeyList {
  private readonly api = inject(ApiClient);
  private readonly dialogs = inject(Dialogs);
  private readonly toasts = inject(Toasts);

  /** Whose keys, by ID or "me". */
  readonly user = input.required<string>();
  /** Whether they are the caller's, who alone may make them. */
  readonly own = input(false);

  protected readonly data = new Loaded<ApiKey[]>();
  protected readonly ago = relativeTime;

  constructor() {
    effect(() => {
      this.user();
      untracked(() => {
        this.data.clear();
        void this.load();
      });
    });
  }

  protected load(): Promise<void> {
    const user = this.user();
    return this.data.load(async () => {
      const response = await this.api.get(
        ListApiKeysResponseSchema,
        url`/v1/users/${user}/apiKeys`,
        { query: { pageSize: 200 } },
      );
      return response.apiKeys;
    }, 'There is no such user.');
  }

  protected date(at: Timestamp | undefined): Date | null {
    return at ? timestampDate(at) : null;
  }

  protected expired(key: ApiKey): boolean {
    return !!key.expireTime && timestampDate(key.expireTime) <= new Date();
  }

  protected may(key: ApiKey): string {
    return key.permissions.map(permissionLabel).join(', ') || 'Everything its user may';
  }

  protected add(): void {
    this.dialogs
      // Not closed by Escape or a stray click: the secret would be lost.
      .open(ApiKeyDialog, undefined, '30rem', true)
      .closed.subscribe(() => void this.load());
  }

  protected async remove(key: ApiKey): Promise<void> {
    const sure = await this.dialogs.confirm({
      title: `Delete ${key.displayName}?`,
      message: 'Whatever uses this key stops working at once.',
      confirm: 'Delete key',
      danger: true,
    });
    if (!sure) {
      return;
    }
    try {
      await this.api.delete(url`/v1/users/${this.user()}/apiKeys/${key.id}`);
      this.toasts.show('Deleted.', 'success');
    } catch (error) {
      this.toasts.show(errorMessage(error), 'error');
    }
    await this.load();
  }
}
