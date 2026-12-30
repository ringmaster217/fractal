import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { Component, inject, signal, viewChild } from '@angular/core';

import { errorMessage } from '../../core/api/errors';
import { DialogFrame } from '../../shared/dialog';
import { type TranscodeChoice, TranscodeOptions } from '../jobs/transcode-options';

export type { TranscodeChoice };

export interface TranscodeRequest {
  title: string;
  /** Whether it is a whole show or season. */
  many: boolean;
  /** Queues the work and says what was queued. */
  run: (choice: TranscodeChoice) => Promise<string>;
}

/** Queues a title to be transcoded. */
@Component({
  selector: 'app-transcode-dialog',
  imports: [DialogFrame, TranscodeOptions],
  template: `
    <app-dialog-frame [title]="data.title">
      <form id="transcode-form" class="flex flex-col gap-4" (submit)="queue($event)">
        @if (error()) {
          <p class="field-error" role="alert">{{ error() }}</p>
        }
        <app-transcode-options [many]="data.many" />
      </form>
      <ng-container actions>
        <button type="button" class="btn" (click)="ref.close()">Cancel</button>
        <button
          type="submit"
          form="transcode-form"
          class="btn btn-primary"
          [disabled]="busy() || options()?.incomplete()"
        >
          Queue
        </button>
      </ng-container>
    </app-dialog-frame>
  `,
})
export class TranscodeDialog {
  protected readonly data = inject<TranscodeRequest>(DIALOG_DATA);
  protected readonly ref = inject<DialogRef<string>>(DialogRef);
  protected readonly options = viewChild(TranscodeOptions);

  protected readonly busy = signal(false);
  protected readonly error = signal('');

  protected async queue(event: Event): Promise<void> {
    event.preventDefault();
    this.busy.set(true);
    this.error.set('');
    try {
      this.ref.close(await this.data.run(this.options()!.choice()));
    } catch (error) {
      this.error.set(errorMessage(error));
    } finally {
      this.busy.set(false);
    }
  }
}
