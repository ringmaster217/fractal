import { Component, computed, input } from '@angular/core';

/** A bar. A null value shows that something is happening, not how far along. */
@Component({
  selector: 'app-progress',
  host: {
    role: 'progressbar',
    class: 'block h-1 overflow-hidden rounded-full bg-faint',
    'aria-valuemin': '0',
    'aria-valuemax': '100',
    '[attr.aria-label]': 'label()',
    '[attr.aria-valuenow]': 'percent()',
  },
  template: `
    <div
      class="h-full"
      [class]="percent() === null ? 'w-1/3 animate-pulse bg-accent' : tone()"
      [style.width.%]="percent()"
    ></div>
  `,
})
export class Progress {
  readonly value = input<number | null>(null);
  readonly label = input.required<string>();
  readonly tone = input('bg-accent');

  protected readonly percent = computed(() => {
    const value = this.value();
    return value === null ? null : Math.round(Math.min(100, Math.max(0, value)));
  });
}
