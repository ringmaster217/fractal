import {
  Component,
  computed,
  DestroyRef,
  effect,
  ElementRef,
  inject,
  Injectable,
  input,
  signal,
  untracked,
  viewChild,
} from '@angular/core';
import { type Image } from '@gen/fractal/v1/image_pb';
import { decode } from 'blurhash';

import { ApiClient } from '../core/api/client';
import { ApiError } from '../core/api/errors';

/** The widths the server makes (spec section 10.4). */
const WIDTHS = [92, 154, 185, 342, 500, 780, 1280];

/** The size to ask for to fill width CSS pixels. */
export function imageSize(width: number, pixelRatio = 1): string {
  const wanted = width * Math.min(pixelRatio, 2);
  const size = WIDTHS.find((w) => w >= wanted);
  return size ? `w${size}` : 'original';
}

/** How images have to be fetched, learned from the first that is refused. */
@Injectable({ providedIn: 'root' })
export class ImageAccess {
  /** The server does not give images to <img> tags, which send no token. */
  readonly needsToken = signal(false);
}

const RETRIES = 3;
export const RETRY_MS = 2000;

/**
 * A catalog image: a blurred placeholder until the picture arrives, and a
 * fetch with the user's token where the server wants one.
 */
@Component({
  selector: 'app-image',
  host: {
    class: 'relative block overflow-hidden',
    '[style.background-color]': 'image()?.dominantColor || null',
  },
  template: `
    @if (image()?.blurhash && !loaded()) {
      <canvas #placeholder width="32" height="32" class="absolute inset-0 size-full"></canvas>
    }
    @if (source(); as src) {
      <img
        [src]="src"
        [alt]="alt()"
        loading="lazy"
        decoding="async"
        class="absolute inset-0 size-full"
        [class]="fit() === 'cover' ? 'object-cover' : 'object-contain'"
        [class.opacity-0]="!loaded()"
        (load)="loaded.set(true)"
        (error)="failedToLoad()"
      />
    }
    @if (!image() || failed()) {
      @if (alt()) {
        <span
          class="absolute inset-0 flex items-center justify-center p-2 text-center text-[11px] text-muted"
          [attr.aria-hidden]="false"
          role="img"
          [attr.aria-label]="alt()"
          >{{ alt() }}</span
        >
      }
    }
  `,
})
export class AppImage {
  private readonly api = inject(ApiClient);
  private readonly access = inject(ImageAccess);
  private readonly canvas = viewChild<ElementRef<HTMLCanvasElement>>('placeholder');

  readonly image = input<Image>();
  readonly alt = input.required<string>();
  /** The width it is shown at, in CSS pixels. */
  readonly width = input(200);
  readonly fit = input<'cover' | 'contain'>('cover');

  private readonly url = computed(() => {
    const path = this.image()?.path;
    return path ? `${path}?size=${imageSize(this.width(), window.devicePixelRatio)}` : '';
  });

  protected readonly source = signal('');
  protected readonly loaded = signal(false);
  protected readonly failed = signal(false);

  private objectUrl = '';
  private fetched = false;
  private abort = new AbortController();

  constructor() {
    effect(() => {
      const url = this.url();
      untracked(() => this.show(url));
    });
    effect(() => {
      const hash = this.image()?.blurhash;
      const context = this.canvas()?.nativeElement.getContext('2d');
      if (hash && context) {
        try {
          const data = context.createImageData(32, 32);
          data.data.set(decode(hash, 32, 32));
          context.putImageData(data, 0, 0);
        } catch {
          // Not a blurhash: the dominant colour does.
        }
      }
    });
    inject(DestroyRef).onDestroy(() => this.release());
  }

  protected failedToLoad(): void {
    if (this.fetched) {
      this.failed.set(true);
      this.source.set('');
      return;
    }
    void this.fetch(this.url());
  }

  private show(url: string): void {
    this.release();
    this.abort = new AbortController();
    this.fetched = false;
    this.loaded.set(false);
    this.failed.set(false);
    this.source.set('');
    if (!url) {
      return;
    }
    if (this.access.needsToken()) {
      void this.fetch(url);
    } else {
      this.source.set(url);
    }
  }

  /**
   * Fetches what an <img> could not: an image the server wants a token for, or
   * one it has not finished downloading.
   */
  private async fetch(url: string): Promise<void> {
    this.fetched = true;
    this.source.set('');
    const { signal } = this.abort;
    for (let attempt = 0; attempt < RETRIES && !signal.aborted; attempt++) {
      try {
        const response = await this.api.raw(url, {
          auth: this.access.needsToken(),
          signal,
        });
        if (response.status === 202) {
          await new Promise((resolve) => setTimeout(resolve, RETRY_MS));
          continue;
        }
        const blob = await response.blob();
        if (!signal.aborted) {
          this.objectUrl = URL.createObjectURL(blob);
          this.source.set(this.objectUrl);
        }
        return;
      } catch (error) {
        if (error instanceof ApiError && error.httpStatus === 401 && !this.access.needsToken()) {
          this.access.needsToken.set(true);
          continue;
        }
        break;
      }
    }
    if (!signal.aborted) {
      this.failed.set(true);
    }
  }

  private release(): void {
    this.abort.abort();
    if (this.objectUrl) {
      URL.revokeObjectURL(this.objectUrl);
      this.objectUrl = '';
    }
  }
}
