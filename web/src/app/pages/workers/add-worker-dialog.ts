import { DialogRef } from '@angular/cdk/dialog';
import { Component, inject, signal } from '@angular/core';
import {
  CreatePersistentWorkerResponseSchema,
  Worker_Class,
  WorkerSchema,
} from '@gen/fractal/v1/worker_pb';

import { ApiClient } from '../../core/api/client';
import { ApiError, errorMessage } from '../../core/api/errors';
import { DialogFrame } from '../../shared/dialog';
import { TokenView } from './token-view';
import { readLabels } from './worker-data';

/** Adds a persistent worker, then shows how to start it. */
@Component({
  selector: 'app-add-worker-dialog',
  imports: [DialogFrame, TokenView],
  template: `
    <app-dialog-frame [title]="made() ? 'Start the worker' : 'Add a worker'">
      @if (made(); as worker) {
        <app-token-view [token]="worker.token" [workerId]="worker.id" />
      } @else {
        <form id="add-worker-form" class="flex flex-col gap-4" (submit)="add($event)">
          @if (error()) {
            <p class="field-error" role="alert">{{ error() }}</p>
          }
          <label class="field">
            <span class="field-label">ID</span>
            <input class="input font-mono" name="id" required autocomplete="off" />
            <span class="field-hint">Letters, digits, - and _. It cannot be changed.</span>
            @if (problem('id'); as p) {
              <span class="field-error">{{ p }}</span>
            }
          </label>
          <label class="field">
            <span class="field-label">Name</span>
            <input class="input" name="displayName" autocomplete="off" />
            @if (problem('displayName'); as p) {
              <span class="field-error">{{ p }}</span>
            }
          </label>
          <label class="field">
            <span class="field-label">Tasks at once</span>
            <input class="input w-28" name="maxConcurrentTasks" type="number" min="0" />
            <span class="field-hint">Left empty, the worker says how many.</span>
            @if (problem('maxConcurrentTasks'); as p) {
              <span class="field-error">{{ p }}</span>
            }
          </label>
          <label class="field">
            <span class="field-label">Labels</span>
            <textarea class="input h-auto font-mono" name="labels" rows="2"></textarea>
            <span class="field-hint">
              One key=value a line. Profiles may ask for workers with a label.
            </span>
            @if (problem('labels'); as p) {
              <span class="field-error">{{ p }}</span>
            }
          </label>
        </form>
      }
      <ng-container actions>
        @if (made()) {
          <button type="button" class="btn btn-primary" (click)="ref.close(true)">Done</button>
        } @else {
          <button type="button" class="btn" (click)="ref.close()">Cancel</button>
          <button type="submit" form="add-worker-form" class="btn btn-primary" [disabled]="busy()">
            Add
          </button>
        }
      </ng-container>
    </app-dialog-frame>
  `,
})
export class AddWorkerDialog {
  private readonly api = inject(ApiClient);
  protected readonly ref = inject<DialogRef<boolean>>(DialogRef);

  protected readonly made = signal<{ id: string; token: string } | null>(null);
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  private readonly failure = signal<ApiError | null>(null);
  private readonly badLabels = signal(false);

  constructor() {
    // A stray click must not lose a token that cannot be shown again.
    this.ref.disableClose = true;
  }

  protected problem(field: string): string | undefined {
    if (field === 'labels' && this.badLabels()) {
      return 'Each line must be key=value.';
    }
    return this.failure()?.violation(field);
  }

  protected async add(event: Event): Promise<void> {
    event.preventDefault();
    const form = new FormData(event.target as HTMLFormElement);
    const text = (name: string) => ((form.get(name) as string | null) ?? '').trim();
    const labels = readLabels(text('labels'));
    this.badLabels.set(!labels);
    this.error.set('');
    this.failure.set(null);
    if (!labels) {
      return;
    }
    const id = text('id');
    this.busy.set(true);
    try {
      const { registrationToken } = await this.api.post(
        CreatePersistentWorkerResponseSchema,
        '/v1/workers',
        {
          schema: WorkerSchema,
          value: {
            workerClass: Worker_Class.PERSISTENT,
            displayName: text('displayName'),
            maxConcurrentTasks: Number(text('maxConcurrentTasks')) || 0,
            labels,
          },
        },
        { query: { id } },
      );
      this.made.set({ id, token: registrationToken });
    } catch (error) {
      this.failure.set(error instanceof ApiError ? error : null);
      this.error.set(errorMessage(error));
    } finally {
      this.busy.set(false);
    }
  }
}
