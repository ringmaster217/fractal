import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { Component, inject, signal } from '@angular/core';
import { timestampDate, timestampFromDate } from '@bufbuild/protobuf/wkt';
import { type WorkerPool, WorkerPoolSchema } from '@gen/fractal/v1/worker_pb';

import { ApiClient } from '../../core/api/client';
import { ApiError, errorMessage } from '../../core/api/errors';
import { DialogFrame } from '../../shared/dialog';
import { durationInput, parseDuration, seconds } from '../../shared/format';
import { Toggle } from '../../shared/toggle';
import { TokenView } from './token-view';
import { labelText, poolPath, readLabels } from './worker-data';

/** A datetime-local value, in the browser's own time. */
function localInput(date: Date): string {
  const shifted = new Date(date.getTime() - date.getTimezoneOffset() * 60_000);
  return shifted.toISOString().slice(0, 16);
}

/** Adds a pool, or changes one. */
@Component({
  selector: 'app-pool-dialog',
  imports: [DialogFrame, Toggle, TokenView],
  template: `
    <app-dialog-frame
      [title]="token() ? 'Start workers' : pool ? 'Edit ' + pool.displayName : 'Add a pool'"
    >
      @if (token()) {
        <app-token-view [token]="token()" [enrolls]="true" />
      } @else {
        <form id="pool-form" class="flex flex-col gap-4" (submit)="save($event)">
          @if (error()) {
            <p class="field-error" role="alert">{{ error() }}</p>
          }
          @if (!pool) {
            <label class="field">
              <span class="field-label">ID</span>
              <input class="input font-mono" name="id" required autocomplete="off" />
              <span class="field-hint">Letters, digits, - and _. It cannot be changed.</span>
              @if (problem('id'); as p) {
                <span class="field-error">{{ p }}</span>
              }
            </label>
          }
          <label class="field">
            <span class="field-label">Name</span>
            <input class="input" name="displayName" required [value]="pool?.displayName ?? ''" />
            @if (problem('displayName'); as p) {
              <span class="field-error">{{ p }}</span>
            }
          </label>
          <div class="grid gap-4 sm:grid-cols-3">
            <label class="field">
              <span class="field-label">Most workers</span>
              <input
                class="input"
                type="number"
                min="0"
                name="maxWorkers"
                [value]="pool?.maxWorkers || ''"
              />
              <span class="field-hint">Empty: no limit.</span>
              @if (problem('maxWorkers'); as p) {
                <span class="field-error">{{ p }}</span>
              }
            </label>
            <label class="field">
              <span class="field-label">Tasks at once, each</span>
              <input
                class="input"
                type="number"
                min="0"
                name="defaultMaxConcurrentTasks"
                [value]="pool?.defaultMaxConcurrentTasks || ''"
              />
              <span class="field-hint">Empty: the worker says.</span>
              @if (problem('defaultMaxConcurrentTasks'); as p) {
                <span class="field-error">{{ p }}</span>
              }
            </label>
            <label class="field">
              <span class="field-label">Forgotten after</span>
              <input class="input" name="registrationTtl" placeholder="2m" [value]="ttl" />
              <span class="field-hint">Of silence. Empty: the server's setting.</span>
              @if (problem('registrationTtl'); as p) {
                <span class="field-error">{{ p }}</span>
              }
            </label>
          </div>
          <label class="field">
            <span class="field-label">Labels its workers get</span>
            <textarea class="input h-auto font-mono" name="defaultLabels" rows="2" [value]="labels">
            </textarea>
            <span class="field-hint">One key=value a line.</span>
            @if (problem('defaultLabels'); as p) {
              <span class="field-error">{{ p }}</span>
            }
          </label>
          <label class="field">
            <span class="field-label">The token stops enrolling at</span>
            <input
              class="input w-60"
              type="datetime-local"
              name="enrollmentTokenExpireTime"
              [value]="expires"
            />
            <span class="field-hint">Empty: never.</span>
            @if (problem('enrollmentTokenExpireTime'); as p) {
              <span class="field-error">{{ p }}</span>
            }
          </label>
          @if (pool) {
            <app-toggle [checked]="enabled()" (checkedChange)="enabled.set($event)">
              New workers may enroll
            </app-toggle>
          }
        </form>
      }
      <ng-container actions>
        @if (token()) {
          <button type="button" class="btn btn-primary" (click)="ref.close(true)">Done</button>
        } @else {
          <button type="button" class="btn" (click)="ref.close()">Cancel</button>
          <button type="submit" form="pool-form" class="btn btn-primary" [disabled]="busy()">
            {{ pool ? 'Save' : 'Add' }}
          </button>
        }
      </ng-container>
    </app-dialog-frame>
  `,
})
export class PoolDialog {
  private readonly api = inject(ApiClient);
  protected readonly ref = inject<DialogRef<boolean>>(DialogRef);
  /** The pool being changed; none for a new one. */
  protected readonly pool = inject<WorkerPool | null>(DIALOG_DATA);

  protected readonly ttl = this.pool?.registrationTtl
    ? durationInput(seconds(this.pool.registrationTtl))
    : '';
  protected readonly labels = labelText(this.pool?.defaultLabels ?? {});
  protected readonly expires = this.pool?.enrollmentTokenExpireTime
    ? localInput(timestampDate(this.pool.enrollmentTokenExpireTime))
    : '';

  protected readonly enabled = signal(this.pool?.enabled ?? true);
  protected readonly token = signal('');
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  private readonly failure = signal<ApiError | null>(null);
  private readonly local = signal<Record<string, string>>({});

  constructor() {
    this.ref.disableClose = true;
  }

  protected problem(field: string): string | undefined {
    return this.local()[field] ?? this.failure()?.violation(field);
  }

  protected async save(event: Event): Promise<void> {
    event.preventDefault();
    const form = new FormData(event.target as HTMLFormElement);
    const text = (name: string) => ((form.get(name) as string | null) ?? '').trim();

    const labels = readLabels(text('defaultLabels'));
    const ttl = text('registrationTtl') ? parseDuration(text('registrationTtl')) : 0;
    const problems: Record<string, string> = {};
    if (!labels) {
      problems['defaultLabels'] = 'Each line must be key=value.';
    }
    if (ttl === null) {
      problems['registrationTtl'] = 'Write a time such as 90s or 5m.';
    }
    this.local.set(problems);
    this.error.set('');
    this.failure.set(null);
    if (!labels || ttl === null) {
      return;
    }

    const expiry = text('enrollmentTokenExpireTime');
    const value = {
      displayName: text('displayName'),
      maxWorkers: Number(text('maxWorkers')) || 0,
      defaultMaxConcurrentTasks: Number(text('defaultMaxConcurrentTasks')) || 0,
      registrationTtl: ttl ? { seconds: BigInt(Math.round(ttl)) } : undefined,
      defaultLabels: labels,
      enrollmentTokenExpireTime: expiry ? timestampFromDate(new Date(expiry)) : undefined,
      enabled: this.enabled(),
    };
    this.busy.set(true);
    try {
      if (this.pool) {
        await this.update(this.pool, value, {
          displayName: value.displayName !== this.pool.displayName,
          maxWorkers: value.maxWorkers !== this.pool.maxWorkers,
          defaultMaxConcurrentTasks:
            value.defaultMaxConcurrentTasks !== this.pool.defaultMaxConcurrentTasks,
          registrationTtl: text('registrationTtl') !== this.ttl,
          defaultLabels: text('defaultLabels') !== this.labels,
          // The input holds whole minutes, so only a change to it counts.
          enrollmentTokenExpireTime: expiry !== this.expires,
          enabled: value.enabled !== this.pool.enabled,
        });
        this.ref.close(true);
      } else {
        const made = await this.api.post(
          WorkerPoolSchema,
          '/v1/workerPools',
          { schema: WorkerPoolSchema, value },
          { query: { id: text('id') } },
        );
        this.token.set(made.enrollmentToken);
      }
    } catch (error) {
      this.failure.set(error instanceof ApiError ? error : null);
      this.error.set(
        error instanceof ApiError && error.status === 'ABORTED'
          ? 'The pool was changed meanwhile. Close this and edit it again.'
          : errorMessage(error),
      );
    } finally {
      this.busy.set(false);
    }
  }

  private async update(
    pool: WorkerPool,
    value: object,
    changes: Record<string, boolean>,
  ): Promise<void> {
    const changed = Object.keys(changes).filter((field) => changes[field]);
    if (changed.length) {
      await this.api.patch(
        WorkerPoolSchema,
        poolPath(pool.id),
        { ...value, etag: pool.etag },
        changed,
      );
    }
  }
}
