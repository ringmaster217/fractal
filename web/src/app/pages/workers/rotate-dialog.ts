import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { Component, inject, signal } from '@angular/core';

import { errorMessage } from '../../core/api/errors';
import { DialogFrame } from '../../shared/dialog';
import { TokenView } from './token-view';

export interface Rotation {
  title: string;
  /** Who uses the token now. */
  holder: string;
  workerId?: string;
  enrolls?: boolean;
  /** Makes the new token; the old one stays good for graceSeconds. */
  run: (graceSeconds: number) => Promise<string>;
}

const CHOICES = [
  { seconds: 0, label: 'Stops working at once' },
  { seconds: 3600, label: 'Works for one more hour' },
  { seconds: 86_400, label: 'Works for one more day' },
  { seconds: 604_800, label: 'Works for one more week' },
];

/** Replaces a token with a new one. */
@Component({
  selector: 'app-rotate-dialog',
  imports: [DialogFrame, TokenView],
  template: `
    <app-dialog-frame [title]="data.title">
      @if (token()) {
        <app-token-view
          [token]="token()"
          [workerId]="data.workerId ?? ''"
          [enrolls]="data.enrolls ?? false"
        />
      } @else {
        <form id="rotate-form" class="flex flex-col gap-4" (submit)="rotate($event)">
          @if (error()) {
            <p class="field-error" role="alert">{{ error() }}</p>
          }
          <p>{{ data.holder }} must be given the new token.</p>
          <label class="field">
            <span class="field-label">The old token</span>
            <select class="input" name="grace">
              @for (choice of choices; track choice.seconds) {
                <option [value]="choice.seconds">{{ choice.label }}</option>
              }
            </select>
          </label>
        </form>
      }
      <ng-container actions>
        @if (token()) {
          <button type="button" class="btn btn-primary" (click)="ref.close()">Done</button>
        } @else {
          <button type="button" class="btn" (click)="ref.close()">Cancel</button>
          <button type="submit" form="rotate-form" class="btn btn-primary" [disabled]="busy()">
            New token
          </button>
        }
      </ng-container>
    </app-dialog-frame>
  `,
})
export class RotateDialog {
  protected readonly data = inject<Rotation>(DIALOG_DATA);
  protected readonly ref = inject<DialogRef<void>>(DialogRef);

  protected readonly choices = CHOICES;
  protected readonly token = signal('');
  protected readonly busy = signal(false);
  protected readonly error = signal('');

  constructor() {
    this.ref.disableClose = true;
  }

  protected async rotate(event: Event): Promise<void> {
    event.preventDefault();
    const form = new FormData(event.target as HTMLFormElement);
    this.busy.set(true);
    this.error.set('');
    try {
      this.token.set(await this.data.run(Number(form.get('grace'))));
    } catch (error) {
      this.error.set(errorMessage(error));
    } finally {
      this.busy.set(false);
    }
  }
}
