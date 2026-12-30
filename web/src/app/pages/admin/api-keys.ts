import { Component, computed, inject, input, signal } from '@angular/core';
import { Router } from '@angular/router';
import { ListUsersResponseSchema, type User } from '@gen/fractal/v1/user_pb';

import { Auth } from '../../core/auth/auth';
import { ApiClient } from '../../core/api/client';
import { errorMessage } from '../../core/api/errors';
import { Toasts } from '../../shared/toasts';
import { ApiKeyList } from './api-key-list';
import { displayNameOf } from './user-data';

/** An administrator's view of API keys: their own, or any user's. */
@Component({
  selector: 'app-api-keys',
  imports: [ApiKeyList],
  template: `
    <div class="flex flex-col">
      <div class="flex items-center gap-3 border-b border-line bg-card px-5 py-3">
        <h1 class="min-w-0 flex-1 text-sm font-semibold">API keys</h1>
        <label class="flex items-center gap-2 text-xs text-muted">
          Of
          <select class="input w-48" name="user" (change)="choose($any($event.target).value)">
            @for (u of users(); track u.id) {
              <option [value]="u.id" [selected]="u.id === chosen()">
                {{ name(u) }}{{ u.id === me() ? ' (you)' : '' }}
              </option>
            }
          </select>
        </label>
      </div>
      <app-api-key-list [user]="chosen()" [own]="chosen() === me()" />
    </div>
  `,
})
export class ApiKeys {
  private readonly api = inject(ApiClient);
  private readonly auth = inject(Auth);
  private readonly router = inject(Router);

  /** From the query: whose keys, or the caller's. */
  readonly user = input<string>();

  protected readonly users = signal<User[]>([]);
  protected readonly name = displayNameOf;
  protected readonly me = computed(() => this.auth.user()?.id ?? '');
  protected readonly chosen = computed(() => this.user() || this.me());

  constructor() {
    const toasts = inject(Toasts);
    this.api
      .get(ListUsersResponseSchema, '/v1/users', {
        query: { pageSize: 500, orderBy: 'username' },
      })
      .then((response) => this.users.set(response.users))
      .catch((error: unknown) => toasts.show(errorMessage(error), 'error'));
  }

  protected choose(id: string): void {
    void this.router.navigate(['/admin/api-keys'], {
      queryParams: { user: id === this.me() ? null : id },
    });
  }
}
