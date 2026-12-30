import { Component, input } from '@angular/core';

/** A square that repeats in its own corner. */
@Component({
  selector: 'app-logo',
  host: { class: 'inline-flex', 'aria-hidden': 'true' },
  template: `
    <svg [attr.width]="size()" [attr.height]="size()" viewBox="0 0 24 24" fill="#6366f1">
      <path d="M2 2h12v12H2z" />
      <path d="M15.5 2H22v6.500h-6.5zM2 15.500h6.500V22H2z" opacity="0.75" />
      <path
        d="M15.5 10H19v3.500h-3.5zM10 15.500h3.500V19H10zM15.5 15.500H22V22h-6.5z"
        opacity="0.5"
      />
    </svg>
  `,
})
export class Logo {
  readonly size = input(24);
}
