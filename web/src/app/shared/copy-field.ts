import { Component, type ElementRef, input, signal, viewChild } from '@angular/core';

let fields = 0;

/** Text to be copied elsewhere, such as a token or a command. */
@Component({
  selector: 'app-copy-field',
  host: { class: 'field' },
  template: `
    <label class="field-label" [for]="id">{{ label() }}</label>
    <div class="flex items-start gap-2">
      <textarea
        #box
        readonly
        class="input h-auto flex-1 resize-none font-mono text-[11px] break-all"
        [id]="id"
        [rows]="rows()"
        [value]="value()"
        (focus)="box.select()"
      ></textarea>
      <button type="button" class="btn" [attr.aria-label]="'Copy ' + label()" (click)="copy()">
        {{ copied() ? 'Copied' : 'Copy' }}
      </button>
    </div>
  `,
})
export class CopyField {
  readonly label = input.required<string>();
  readonly value = input.required<string>();
  readonly rows = input(2);

  protected readonly id = `copy-${++fields}`;
  protected readonly copied = signal(false);
  private readonly box = viewChild.required<ElementRef<HTMLTextAreaElement>>('box');

  protected async copy(): Promise<void> {
    try {
      await navigator.clipboard.writeText(this.value());
    } catch {
      // A page served over plain HTTP from another host has no clipboard.
      this.box().nativeElement.select();
      if (!document.execCommand?.('copy')) {
        return;
      }
    }
    this.copied.set(true);
  }
}
