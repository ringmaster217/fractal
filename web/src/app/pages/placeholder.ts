import { Component, inject } from '@angular/core';
import { toSignal } from '@angular/core/rxjs-interop';
import { ActivatedRoute } from '@angular/router';

/** A page whose route exists before the page does. */
@Component({
  selector: 'app-placeholder',
  template: `
    <div class="p-6">
      <h1 class="text-base font-semibold">{{ title() }}</h1>
      <p class="mt-2 text-muted">This page isn't available yet.</p>
    </div>
  `,
})
export class Placeholder {
  protected readonly title = toSignal(inject(ActivatedRoute).title);
}
