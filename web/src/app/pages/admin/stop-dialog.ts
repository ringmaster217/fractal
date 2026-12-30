import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { Component, inject } from '@angular/core';

import { DialogFrame } from '../../shared/dialog';

/** Asks before stopping a stream, with words for who is watching. */
@Component({
  selector: 'app-stop-dialog',
  imports: [DialogFrame],
  template: `
    <app-dialog-frame title="Stop this stream?">
      <form id="stop-form" class="flex flex-col gap-3" (submit)="stop($event)">
        <p>{{ what }}</p>
        <label class="field">
          <span class="field-label">Message</span>
          <input class="input" name="message" maxlength="200" autocomplete="off" />
          <span class="field-hint">Optional. Shown on their screen.</span>
        </label>
      </form>
      <ng-container actions>
        <button type="button" class="btn" (click)="ref.close()">Cancel</button>
        <button type="submit" form="stop-form" class="btn btn-danger">Stop stream</button>
      </ng-container>
    </app-dialog-frame>
  `,
})
export class StopDialog {
  /** Closes with the message, "" for none. */
  protected readonly ref = inject<DialogRef<string>>(DialogRef);
  protected readonly what = inject<string>(DIALOG_DATA);

  protected stop(event: Event): void {
    event.preventDefault();
    const form = new FormData(event.target as HTMLFormElement);
    this.ref.close(((form.get('message') as string | null) ?? '').trim());
  }
}
