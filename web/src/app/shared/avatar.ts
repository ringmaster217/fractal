import { Component, computed, input } from '@angular/core';
import { type Image } from '@gen/fractal/v1/image_pb';

import { AppImage } from './image';

/** A user's or person's picture, or their initial. */
@Component({
  selector: 'app-avatar',
  imports: [AppImage],
  host: {
    class:
      'inline-flex shrink-0 items-center justify-center overflow-hidden rounded-full bg-accent-solid font-semibold text-white',
    'aria-hidden': 'true',
    '[style.width.px]': 'size()',
    '[style.height.px]': 'size()',
    '[style.font-size.px]': 'size() * 0.45',
  },
  template: `
    @if (image(); as picture) {
      <app-image class="size-full" [image]="picture" [width]="size()" alt="" />
    } @else {
      <!-- Drawn, not written: it is no word of whatever holds the avatar. -->
      <span class="before:content-[attr(data-initial)]" [attr.data-initial]="initial()"></span>
    }
  `,
})
export class Avatar {
  readonly name = input.required<string>();
  readonly image = input<Image>();
  readonly size = input(24);

  protected readonly initial = computed(() => this.name().trim().charAt(0).toUpperCase());
}
