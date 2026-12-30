import { Component, input, output } from '@angular/core';
import { RouterLink } from '@angular/router';
import { type Image } from '@gen/fractal/v1/image_pb';

import { Icon } from './icon';
import { AppImage } from './image';
import { Progress } from './progress';
import { type Tone } from './state-tag';

export interface Badge {
  text: string;
  tone?: Tone;
}

const BADGES: Record<Tone, string> = {
  success: 'bg-success text-rail',
  warn: 'bg-warn text-rail',
  danger: 'bg-danger-solid text-white',
  accent: 'bg-accent-solid text-white',
  neutral: 'bg-rail/80 text-fg',
};

/** A film or show in a grid. */
@Component({
  selector: 'app-poster-card',
  imports: [AppImage, Icon, Progress, RouterLink],
  host: { class: 'group relative block min-w-0' },
  template: `
    <a class="block rounded" [routerLink]="link()">
      <div
        class="relative overflow-hidden rounded bg-card transition-transform group-hover:-translate-y-0.5"
      >
        <app-image class="aspect-2/3" [image]="image()" [alt]="title()" [width]="width()" />
        @if (badges().length) {
          <div class="absolute top-1.5 left-1.5 flex flex-wrap gap-1">
            @for (badge of badges(); track badge.text) {
              <span
                class="rounded-sm px-1.5 py-0.5 text-[10px] font-semibold"
                [class]="badgeClass(badge)"
                >{{ badge.text }}</span
              >
            }
          </div>
        }
        @if (progress(); as value) {
          <app-progress
            class="absolute inset-x-0 bottom-0 h-0.5 rounded-none"
            [value]="value"
            label="Watched"
          />
        }
      </div>
      <p class="mt-2 truncate text-xs font-medium group-hover:text-accent-fg">{{ title() }}</p>
      <p class="truncate text-[11px] text-muted">{{ meta() }}</p>
    </a>
    @if (playable()) {
      <!-- Over the middle of the poster, outside the link. -->
      <div
        class="pointer-events-none absolute inset-x-0 top-0 flex aspect-2/3 items-center justify-center"
      >
        <button
          type="button"
          class="pointer-events-auto flex size-10 items-center justify-center rounded-full border border-white/30 bg-accent/90 text-white opacity-0 group-hover:opacity-100 focus-visible:opacity-100"
          [attr.aria-label]="'Play ' + title()"
          (click)="playRequested.emit()"
        >
          <app-icon name="play" />
        </button>
      </div>
    }
  `,
})
export class PosterCard {
  readonly title = input.required<string>();
  /** The line under the title: a year, or an episode count. */
  readonly meta = input('');
  readonly image = input<Image>();
  readonly link = input.required<string | unknown[]>();
  /** Percent watched, shown when above zero. */
  readonly progress = input(0);
  readonly badges = input<Badge[]>([]);
  readonly width = input(180);
  readonly playable = input(false);
  readonly playRequested = output<void>();

  protected badgeClass(badge: Badge): string {
    return BADGES[badge.tone ?? 'neutral'];
  }
}

/** Something to carry on watching. */
@Component({
  selector: 'app-backdrop-card',
  imports: [AppImage, Icon, Progress, RouterLink],
  host: { class: 'group relative block min-w-0' },
  template: `
    <a class="block rounded" [routerLink]="link()">
      <div class="relative overflow-hidden rounded bg-card">
        <app-image class="aspect-video" [image]="image()" alt="" [width]="width()" />
        <div class="absolute inset-0 bg-linear-to-t from-rail/95 to-transparent to-60%"></div>
        <div class="absolute inset-x-0 bottom-0 p-2.5">
          <p class="truncate text-xs font-semibold">{{ title() }}</p>
          <p class="truncate text-[11px] text-muted">{{ subtitle() }}</p>
          @if (progress() > 0) {
            <app-progress class="mt-2 h-0.5" [value]="progress()" label="Watched" />
          }
          @if (note()) {
            <p class="mt-1 text-[10px] text-muted">{{ note() }}</p>
          }
        </div>
      </div>
    </a>
    @if (playable()) {
      <div class="pointer-events-none absolute inset-0 flex items-center justify-center">
        <button
          type="button"
          class="pointer-events-auto flex size-10 items-center justify-center rounded-full border border-white/30 bg-accent/90 text-white opacity-0 group-hover:opacity-100 focus-visible:opacity-100"
          [attr.aria-label]="'Play ' + title()"
          (click)="playRequested.emit()"
        >
          <app-icon name="play" />
        </button>
      </div>
    }
  `,
})
export class BackdropCard {
  readonly title = input.required<string>();
  readonly subtitle = input('');
  /** Such as "26 min left". */
  readonly note = input('');
  readonly image = input<Image>();
  readonly link = input.required<string | unknown[]>();
  readonly progress = input(0);
  readonly width = input(320);
  readonly playable = input(false);
  readonly playRequested = output<void>();
}
