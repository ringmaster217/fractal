import { Component, computed, input } from '@angular/core';

/** Outline icons on a 24×24 grid. */
const PATHS = {
  home: ['M3 9.5 12 3l9 6.5V21H3V9.5z', 'M9 21v-9h6v9'],
  film: ['M3 3h18v18H3z', 'M7 3v18M17 3v18M3 12h18M3 7.5h4M3 16.5h4M17 7.5h4M17 16.5h4'],
  tv: ['M2 4h20v13H2z', 'M8 21h8M12 17v4'],
  search: ['M11 19a8 8 0 1 0 0-16 8 8 0 0 0 0 16z', 'm21 21-4.35-4.35'],
  jobs: ['M6 6h12v12H6z', 'M9 2v4M15 2v4M9 18v4M15 18v4M2 9h4M2 15h4M18 9h4M18 15h4'],
  settings: ['M4 6h10M18 6h2M4 12h4M12 12h8M4 18h12', 'M16 4v4M10 10v4M18 16v4'],
  menu: ['M4 6h16M4 12h16M4 18h16'],
  signOut: ['M9 21H5V3h4', 'm16 17 5-5-5-5', 'M21 12H9'],
  check: ['M20 6 9 17l-5-5'],
  close: ['M18 6 6 18M6 6l12 12'],
  play: ['M6 4l14 8-14 8V4z'],
  more: ['M12 5h.01M12 12h.01M12 19h.01'],
  folder: ['M3 5h6l2 3h10v11H3V5z'],
  up: ['M12 19V5', 'm5 12 7-7 7 7'],
  heart: ['M12 20s-8-4.9-8-11a4.6 4.6 0 0 1 8-3.1A4.6 4.6 0 0 1 20 9c0 6.1-8 11-8 11z'],
  heartFilled: ['M12 20s-8-4.9-8-11a4.6 4.6 0 0 1 8-3.1A4.6 4.6 0 0 1 20 9c0 6.1-8 11-8 11z'],
  filter: ['M3 5h18l-7 8v6l-4-2v-4L3 5z'],
} as const;

export type IconName = keyof typeof PATHS;

@Component({
  selector: 'app-icon',
  host: { class: 'inline-flex', 'aria-hidden': 'true' },
  template: `
    <svg
      [attr.width]="size()"
      [attr.height]="size()"
      viewBox="0 0 24 24"
      [attr.fill]="name() === 'heartFilled' ? 'currentColor' : 'none'"
      stroke="currentColor"
      stroke-width="1.7"
      stroke-linecap="round"
      stroke-linejoin="round"
    >
      @for (path of paths(); track path) {
        <path [attr.d]="path" />
      }
    </svg>
  `,
})
export class Icon {
  readonly name = input.required<IconName>();
  readonly size = input(16);

  protected readonly paths = computed(() => PATHS[this.name()]);
}
