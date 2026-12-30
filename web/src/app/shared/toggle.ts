import { Component, forwardRef, input, model, signal } from '@angular/core';
import { type ControlValueAccessor, NG_VALUE_ACCESSOR } from '@angular/forms';

/** An on/off switch. Its content is its label. */
@Component({
  selector: 'app-toggle',
  providers: [{ provide: NG_VALUE_ACCESSOR, useExisting: forwardRef(() => Toggle), multi: true }],
  host: { class: 'inline-flex' },
  template: `
    <button
      type="button"
      role="switch"
      class="inline-flex items-center gap-2 rounded disabled:opacity-50"
      [attr.aria-checked]="checked()"
      [attr.aria-label]="label() || null"
      [disabled]="disabled()"
      (click)="toggle()"
      (blur)="touched()"
    >
      <span
        class="relative h-4 w-7 shrink-0 rounded-full transition-colors"
        [class]="checked() ? 'bg-accent' : 'bg-faint'"
        aria-hidden="true"
      >
        <span
          class="absolute top-0.5 left-0.5 size-3 rounded-full bg-white transition-transform"
          [class.translate-x-3]="checked()"
        ></span>
      </span>
      <ng-content />
    </button>
  `,
})
export class Toggle implements ControlValueAccessor {
  readonly checked = model(false);
  /** For a switch with no visible label. */
  readonly label = input('');

  protected readonly disabled = signal(false);

  private changed: (value: boolean) => void = () => undefined;
  protected touched: () => void = () => undefined;

  protected toggle(): void {
    this.checked.set(!this.checked());
    this.changed(this.checked());
  }

  writeValue(value: boolean): void {
    this.checked.set(value === true);
  }

  registerOnChange(fn: (value: boolean) => void): void {
    this.changed = fn;
  }

  registerOnTouched(fn: () => void): void {
    this.touched = fn;
  }

  setDisabledState(disabled: boolean): void {
    this.disabled.set(disabled);
  }
}
