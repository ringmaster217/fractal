import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { Component, inject, signal } from '@angular/core';
import { type Image, Image_Type, type ImageSet } from '@gen/fractal/v1/image_pb';

import { errorMessage } from '../../core/api/errors';
import { DialogFrame } from '../../shared/dialog';
import { AppImage } from '../../shared/image';

export type ImageSource =
  { case: 'imageId'; value: string } | { case: 'content'; value: Uint8Array } | { case: undefined };

export interface ArtworkRequest {
  title: string;
  /** The kinds of picture this title takes. */
  types: Image_Type[];
  images: ImageSet | undefined;
  /** Chooses, uploads or removes a picture, and answers what is shown now. */
  set: (type: Image_Type, source: ImageSource) => Promise<ImageSet | undefined>;
}

const NAMES: Partial<Record<Image_Type, string>> = {
  [Image_Type.POSTER]: 'Poster',
  [Image_Type.BACKDROP]: 'Backdrop',
  [Image_Type.LOGO]: 'Logo',
  [Image_Type.BANNER]: 'Banner',
  [Image_Type.STILL]: 'Still',
};

const CURRENT: Partial<Record<Image_Type, keyof ImageSet>> = {
  [Image_Type.POSTER]: 'poster',
  [Image_Type.BACKDROP]: 'backdrop',
  [Image_Type.LOGO]: 'logo',
  [Image_Type.BANNER]: 'banner',
  [Image_Type.STILL]: 'still',
};

const MAX_BYTES = 20 * 1024 * 1024;

/** Chooses a title's pictures. */
@Component({
  selector: 'app-artwork-dialog',
  imports: [AppImage, DialogFrame],
  template: `
    <app-dialog-frame [title]="data.title">
      @if (error()) {
        <p class="field-error mb-2" role="alert">{{ error() }}</p>
      }
      <div class="flex flex-col gap-5" [attr.aria-busy]="busy()">
        @for (type of data.types; track type) {
          <section>
            <h3 class="group-label mb-2">{{ name(type) }}</h3>
            <ul class="flex flex-wrap gap-2">
              @for (choice of choices(type); track choice.id; let i = $index) {
                <li>
                  <button
                    type="button"
                    class="block rounded border-2 border-transparent aria-pressed:border-accent"
                    [attr.aria-pressed]="choice.id === current(type)?.id"
                    [attr.aria-label]="name(type) + ' ' + (i + 1)"
                    [disabled]="busy()"
                    (click)="choose(type, { case: 'imageId', value: choice.id })"
                  >
                    <app-image
                      [class]="shape(type)"
                      [image]="choice"
                      alt=""
                      fit="contain"
                      [width]="160"
                    />
                  </button>
                </li>
              } @empty {
                <li class="text-xs text-muted">None to choose from.</li>
              }
            </ul>
            <div class="mt-2 flex flex-wrap items-center gap-2">
              <label class="btn">
                Upload…
                <input
                  type="file"
                  class="sr-only"
                  accept="image/jpeg,image/png,image/gif,image/webp"
                  [attr.aria-label]="'Upload a ' + name(type).toLowerCase()"
                  [disabled]="busy()"
                  (change)="upload(type, $any($event.target))"
                />
              </label>
              <button
                type="button"
                class="btn btn-ghost"
                [disabled]="busy() || !current(type)"
                (click)="choose(type, { case: undefined })"
              >
                Show none
              </button>
            </div>
          </section>
        }
      </div>
      <ng-container actions>
        <button type="button" class="btn btn-primary" (click)="ref.close()">Done</button>
      </ng-container>
    </app-dialog-frame>
  `,
})
export class ArtworkDialog {
  protected readonly data = inject<ArtworkRequest>(DIALOG_DATA);
  protected readonly ref = inject<DialogRef<boolean>>(DialogRef);

  private readonly images = signal(this.data.images);
  protected readonly busy = signal(false);
  protected readonly error = signal('');

  protected name(type: Image_Type): string {
    return NAMES[type] ?? '';
  }

  protected shape(type: Image_Type): string {
    return type === Image_Type.POSTER ? 'h-36 w-24' : 'h-20 w-36';
  }

  protected current(type: Image_Type): Image | undefined {
    const key = CURRENT[type];
    return key ? (this.images()?.[key] as Image | undefined) : undefined;
  }

  /** The alternates of a type, with the one shown if it is none of them. */
  protected choices(type: Image_Type): Image[] {
    const alternates = (this.images()?.alternates ?? []).filter((i) => i.type === type);
    const current = this.current(type);
    return current && !alternates.some((i) => i.id === current.id)
      ? [current, ...alternates]
      : alternates;
  }

  protected async upload(type: Image_Type, input: HTMLInputElement): Promise<void> {
    const file = input.files?.[0];
    input.value = '';
    if (!file) {
      return;
    }
    if (file.size > MAX_BYTES) {
      this.error.set('Pictures can be at most 20 MB.');
      return;
    }
    await this.choose(type, { case: 'content', value: new Uint8Array(await file.arrayBuffer()) });
  }

  protected async choose(type: Image_Type, source: ImageSource): Promise<void> {
    this.busy.set(true);
    this.error.set('');
    try {
      this.images.set(await this.data.set(type, source));
    } catch (error) {
      this.error.set(errorMessage(error));
    } finally {
      this.busy.set(false);
    }
  }
}
