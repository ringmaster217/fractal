import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { Component, inject, signal, viewChildren } from '@angular/core';
import { FormsModule } from '@angular/forms';
import {
  type Library,
  Library_ContentType as ContentType,
  LibrarySchema,
} from '@gen/fractal/v1/library_pb';

import { ApiClient, url } from '../../core/api/client';
import { ApiError, errorMessage } from '../../core/api/errors';
import { DialogFrame } from '../../shared/dialog';
import { Icon } from '../../shared/icon';
import { PathPicker, PathPurpose } from '../../shared/path-picker';
import { Toggle } from '../../shared/toggle';

interface Folder {
  key: number;
  path: string;
}

/** Adds a library, or changes one. */
@Component({
  selector: 'app-library-dialog',
  imports: [DialogFrame, FormsModule, Icon, PathPicker, Toggle],
  template: `
    <app-dialog-frame [title]="library ? 'Edit ' + library.displayName : 'Add a library'">
      <form id="library-form" class="flex flex-col gap-4" (submit)="save($event)">
        @if (error()) {
          <p class="field-error" role="alert">{{ error() }}</p>
        }
        @if (!library) {
          <label class="field">
            <span class="field-label">ID</span>
            <input class="input font-mono" name="id" required autocomplete="off" />
            <span class="field-hint">Letters, digits, - and _. It cannot be changed.</span>
            @if (problem('id'); as p) {
              <span class="field-error">{{ p }}</span>
            }
          </label>
        }
        <label class="field">
          <span class="field-label">Name</span>
          <input class="input" name="displayName" required [value]="library?.displayName ?? ''" />
          @if (problem('displayName'); as p) {
            <span class="field-error">{{ p }}</span>
          }
        </label>
        @if (!library) {
          <label class="field w-48">
            <span class="field-label">Type</span>
            <select class="input" name="contentType">
              <option [value]="ContentType.MOVIES">Movies</option>
              <option [value]="ContentType.TV_SHOWS">TV shows</option>
            </select>
          </label>
        }
        <fieldset class="flex flex-col gap-3">
          <legend class="field-label mb-1.5">Folders</legend>
          @for (folder of folders(); track folder.key; let i = $index) {
            <div class="flex items-start gap-2">
              <app-path-picker
                class="flex-1"
                [label]="'Folder ' + (i + 1)"
                [purpose]="purpose"
                [ngModel]="folder.path"
                (ngModelChange)="folder.path = $event"
                [ngModelOptions]="{ standalone: true }"
              />
              @if (folders().length > 1) {
                <button
                  type="button"
                  class="btn btn-ghost btn-icon mt-6"
                  [attr.aria-label]="'Remove folder ' + (i + 1)"
                  (click)="removeFolder(folder.key)"
                >
                  <app-icon name="close" [size]="14" />
                </button>
              }
            </div>
          }
          <button type="button" class="btn self-start" (click)="addFolder('')">
            Add another folder
          </button>
          @if (problem('directories'); as p) {
            <p class="field-error">{{ p }}</p>
          }
        </fieldset>
        <label class="field w-48">
          <span class="field-label">Metadata language</span>
          <input
            class="input"
            name="metadataLanguage"
            placeholder="en-US"
            [value]="library?.metadataLanguage ?? ''"
          />
          <span class="field-hint">Empty: the server's.</span>
          @if (problem('metadataLanguage'); as p) {
            <span class="field-error">{{ p }}</span>
          }
        </label>
        <app-toggle [checked]="enabled()" (checkedChange)="enabled.set($event)">
          Shown, and scanned automatically
        </app-toggle>
      </form>
      <ng-container actions>
        <button type="button" class="btn" (click)="ref.close()">Cancel</button>
        <button
          type="submit"
          form="library-form"
          class="btn btn-primary"
          [disabled]="busy() || blocked()"
        >
          {{ library ? 'Save' : 'Add' }}
        </button>
      </ng-container>
    </app-dialog-frame>
  `,
})
export class LibraryDialog {
  private readonly api = inject(ApiClient);
  protected readonly ref = inject<DialogRef<boolean>>(DialogRef);
  /** The library being changed; none for a new one. */
  protected readonly library = inject<Library | null>(DIALOG_DATA);
  private readonly pickers = viewChildren(PathPicker);

  protected readonly ContentType = ContentType;
  protected readonly purpose = PathPurpose.LIBRARY;
  private keys = 0;
  protected readonly folders = signal<Folder[]>(
    (this.library?.directories ?? ['']).map((path) => ({ key: ++this.keys, path })),
  );
  protected readonly enabled = signal(this.library?.enabled ?? true);
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  private readonly failure = signal<ApiError | null>(null);

  protected addFolder(path: string): void {
    this.folders.update((list) => [...list, { key: ++this.keys, path }]);
  }

  protected removeFolder(key: number): void {
    this.folders.update((list) => list.filter((f) => f.key !== key));
  }

  /** A folder that was checked and found unfit. */
  protected blocked(): boolean {
    return this.pickers().some((p) => p.invalid());
  }

  protected problem(field: string): string | undefined {
    return this.failure()?.violation(field);
  }

  protected async save(event: Event): Promise<void> {
    event.preventDefault();
    const form = new FormData(event.target as HTMLFormElement);
    const text = (name: string) => ((form.get(name) as string | null) ?? '').trim();
    const value = {
      displayName: text('displayName'),
      directories: this.folders()
        .map((f) => f.path.trim())
        .filter((p) => p),
      metadataLanguage: text('metadataLanguage'),
      enabled: this.enabled(),
    };
    this.error.set('');
    this.failure.set(null);
    this.busy.set(true);
    try {
      const library = this.library;
      if (library) {
        const changed = [
          value.displayName !== library.displayName && 'displayName',
          value.directories.join('\n') !== library.directories.join('\n') && 'directories',
          value.metadataLanguage !== library.metadataLanguage && 'metadataLanguage',
          value.enabled !== library.enabled && 'enabled',
        ].filter((field) => field !== false);
        if (changed.length) {
          await this.api.patch(
            LibrarySchema,
            url`/v1/libraries/${library.id}`,
            { ...value, etag: library.etag },
            changed,
          );
        }
      } else {
        await this.api.post(
          LibrarySchema,
          '/v1/libraries',
          {
            schema: LibrarySchema,
            value: { ...value, contentType: Number(text('contentType')) },
          },
          { query: { id: text('id') } },
        );
      }
      this.ref.close(true);
    } catch (error) {
      this.failure.set(error instanceof ApiError ? error : null);
      this.error.set(
        error instanceof ApiError && error.status === 'ABORTED'
          ? 'The library was changed meanwhile. Close this and edit it again.'
          : errorMessage(error),
      );
    } finally {
      this.busy.set(false);
    }
  }
}
