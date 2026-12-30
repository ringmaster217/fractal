import { DIALOG_DATA } from '@angular/cdk/dialog';
import {
  afterNextRender,
  Component,
  type ElementRef,
  inject,
  Injector,
  signal,
  viewChild,
} from '@angular/core';

import { ApiClient } from '../../core/api/client';
import { ApiError, errorMessage } from '../../core/api/errors';
import { DialogFrame } from '../../shared/dialog';

export interface LogRequest {
  title: string;
  path: string;
}

/** The end of a log is what is looked for. */
const TAIL_BYTES = 64 * 1024;

@Component({
  selector: 'app-log-dialog',
  imports: [DialogFrame],
  template: `
    <app-dialog-frame [title]="data.title">
      @if (error()) {
        <p class="field-error" role="alert">{{ error() }}</p>
      }
      <pre
        #log
        tabindex="0"
        aria-label="Log"
        class="max-h-[60dvh] overflow-auto rounded border border-line bg-rail p-3 font-mono text-[11px] whitespace-pre-wrap"
        >{{ text() ?? 'Loading…' }}</pre>
      <ng-container actions>
        <button type="button" class="btn" (click)="load()">Refresh</button>
      </ng-container>
    </app-dialog-frame>
  `,
})
export class LogDialog {
  private readonly api = inject(ApiClient);
  private readonly injector = inject(Injector);
  protected readonly data = inject<LogRequest>(DIALOG_DATA);
  private readonly log = viewChild<ElementRef<HTMLElement>>('log');

  protected readonly text = signal<string | null>(null);
  protected readonly error = signal('');

  constructor() {
    void this.load();
  }

  protected async load(): Promise<void> {
    this.error.set('');
    try {
      const response = await this.api.raw(this.data.path, {
        headers: { Range: `bytes=-${TAIL_BYTES}` },
      });
      this.show((await response.text()) || 'The log is empty.');
    } catch (error) {
      const status = error instanceof ApiError ? error.httpStatus : 0;
      if (status === 404) {
        this.show('There is no log yet.');
      } else if (status === 416) {
        this.show('The log is empty.');
      } else {
        this.show('');
        this.error.set(errorMessage(error));
      }
    }
  }

  private show(text: string): void {
    this.text.set(text);
    afterNextRender(
      () => {
        const element = this.log()?.nativeElement;
        element?.scrollTo?.(0, element.scrollHeight);
      },
      { injector: this.injector },
    );
  }
}
