import { Component, input } from '@angular/core';
import { type Params, RouterLink } from '@angular/router';
import { type Image } from '@gen/fractal/v1/image_pb';

import { AppImage } from '../../shared/image';

export interface LinkedText {
  text: string;
  link: string[];
  query?: Params;
}

/** The top of a title's page: its pictures, what it is, and what can be done. */
@Component({
  selector: 'app-title-header',
  imports: [AppImage, RouterLink],
  template: `
    <div class="relative">
      @if (backdrop()) {
        <div class="absolute inset-0 overflow-hidden" aria-hidden="true">
          <app-image class="size-full opacity-30" [image]="backdrop()" alt="" [width]="1280" />
          <div class="absolute inset-0 bg-linear-to-t from-surface to-transparent"></div>
        </div>
      }
      <div class="relative flex gap-5 p-5 max-sm:flex-col">
        <app-image
          class="shrink-0 self-start rounded bg-card"
          [class]="wide() ? 'aspect-video w-72 max-sm:w-full' : 'aspect-2/3 w-40'"
          [image]="image()"
          [alt]="title()"
          [width]="wide() ? 288 : 160"
        />
        <div class="min-w-0 flex-1">
          @if (parent(); as up) {
            <a class="text-xs text-accent-fg hover:underline" [routerLink]="up.link">{{
              up.text
            }}</a>
          }
          <h1 class="text-xl font-semibold">{{ title() }}</h1>
          @if (facts().length) {
            <p class="mt-1 text-xs text-muted">{{ facts().join(' · ') }}</p>
          }
          @if (links().length) {
            <ul class="mt-2 flex flex-wrap gap-1.5">
              @for (item of links(); track item.text) {
                <li>
                  <a
                    class="rounded-sm bg-faint px-1.5 py-0.5 text-[11px] hover:text-accent-fg"
                    [routerLink]="item.link"
                    [queryParams]="item.query"
                    >{{ item.text }}</a
                  >
                </li>
              }
            </ul>
          }
          <div class="mt-3 flex flex-wrap items-center gap-2">
            <ng-content />
          </div>
          @if (tagline()) {
            <p class="mt-3 text-muted italic">{{ tagline() }}</p>
          }
          @if (overview()) {
            <p class="mt-3 max-w-3xl leading-relaxed">{{ overview() }}</p>
          }
        </div>
      </div>
    </div>
  `,
})
export class TitleHeader {
  readonly title = input.required<string>();
  readonly parent = input<LinkedText>();
  readonly facts = input<string[]>([]);
  readonly links = input<LinkedText[]>([]);
  readonly tagline = input('');
  readonly overview = input('');
  readonly image = input<Image>();
  /** Whether the picture is a still rather than a poster. */
  readonly wide = input(false);
  readonly backdrop = input<Image>();
}
