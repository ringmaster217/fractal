import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { Component, inject, signal } from '@angular/core';
import {
  PurgeTranscodeJobsRequestSchema,
  PurgeTranscodeJobsResponseSchema,
  TranscodeJob_State as State,
} from '@gen/fractal/v1/transcode_job_pb';

import { ApiClient } from '../../core/api/client';
import { errorMessage } from '../../core/api/errors';
import { DialogFrame } from '../../shared/dialog';

export interface PurgeRequest {
  /** The finished states that may be removed. */
  states: State[];
}

const DAY_MS = 24 * 3600 * 1000;

/** Removes the records of finished jobs, saying first how many. */
@Component({
  selector: 'app-purge-dialog',
  imports: [DialogFrame],
  template: `
    <app-dialog-frame title="Purge finished jobs">
      <form id="purge-form" class="flex flex-col gap-4" (submit)="purge($event)">
        @if (error()) {
          <p class="field-error" role="alert">{{ error() }}</p>
        }
        <p>The records of the jobs are removed. Copies already made are kept.</p>
        @if (data.states.length > 1) {
          <fieldset class="flex flex-col gap-1.5">
            <legend class="field-label mb-1.5">Jobs that</legend>
            @for (state of data.states; track state) {
              <label class="flex items-center gap-2 text-xs">
                <input
                  type="checkbox"
                  [name]="'state-' + state"
                  checked
                  (change)="choose(state, $any($event.target).checked)"
                />
                {{ names[state] }}
              </label>
            }
          </fieldset>
        }
        <label class="field w-60">
          <span class="field-label">Ended more than so many days ago</span>
          <input
            class="input"
            type="number"
            name="days"
            min="0"
            step="1"
            placeholder="Any time"
            (input)="since($any($event.target).value)"
          />
        </label>
        <p role="status" data-testid="purge-count">
          @if (count() === null) {
            Counting…
          } @else {
            {{ count() }} {{ count() === 1 ? 'job matches' : 'jobs match' }}.
          }
        </p>
      </form>
      <ng-container actions>
        <button type="button" class="btn" (click)="ref.close()">Cancel</button>
        <button
          type="submit"
          form="purge-form"
          class="btn btn-danger"
          [disabled]="busy() || !count()"
        >
          Purge
        </button>
      </ng-container>
    </app-dialog-frame>
  `,
})
export class PurgeDialog {
  private readonly api = inject(ApiClient);
  protected readonly data = inject<PurgeRequest>(DIALOG_DATA);
  protected readonly ref = inject<DialogRef<string>>(DialogRef);

  protected readonly names: Partial<Record<State, string>> = {
    [State.SUCCEEDED]: 'succeeded',
    [State.FAILED]: 'failed',
    [State.CANCELLED]: 'were cancelled',
  };
  protected readonly count = signal<number | null>(null);
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  private chosen = [...this.data.states];
  private days = 0;
  private asked = 0;

  constructor() {
    void this.preview();
  }

  protected choose(state: State, on: boolean): void {
    this.chosen = on ? [...this.chosen, state] : this.chosen.filter((s) => s !== state);
    void this.preview();
  }

  protected since(value: string): void {
    this.days = Math.max(0, Number(value) || 0);
    void this.preview();
  }

  private filter(): string {
    const states = this.chosen.map((s) => `state = ${State[s]}`).join(' OR ');
    if (!this.days) {
      return states;
    }
    const before = new Date(Date.now() - this.days * DAY_MS).toISOString();
    return `(${states}) AND endTime < "${before}"`;
  }

  private send(validateOnly: boolean) {
    return this.api.post(PurgeTranscodeJobsResponseSchema, '/v1/transcodeJobs:purge', {
      schema: PurgeTranscodeJobsRequestSchema,
      value: { filter: this.filter(), validateOnly },
    });
  }

  private async preview(): Promise<void> {
    const asked = ++this.asked;
    this.count.set(null);
    this.error.set('');
    // No state chosen is no job, not every job.
    if (!this.chosen.length) {
      this.count.set(0);
      return;
    }
    try {
      const { purgedCount } = await this.send(true);
      if (asked === this.asked) {
        this.count.set(purgedCount);
      }
    } catch (error) {
      if (asked === this.asked) {
        this.count.set(0);
        this.error.set(errorMessage(error));
      }
    }
  }

  protected async purge(event: Event): Promise<void> {
    event.preventDefault();
    this.busy.set(true);
    try {
      const { purgedCount } = await this.send(false);
      this.ref.close(`Purged ${purgedCount} ${purgedCount === 1 ? 'job' : 'jobs'}.`);
    } catch (error) {
      this.error.set(errorMessage(error));
    } finally {
      this.busy.set(false);
    }
  }
}
