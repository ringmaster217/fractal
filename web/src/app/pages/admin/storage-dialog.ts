import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { Component, inject, signal, viewChild } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { type StorageLocation, StorageLocationSchema } from '@gen/fractal/v1/storage_location_pb';

import { ApiClient, url } from '../../core/api/client';
import { ApiError, errorMessage } from '../../core/api/errors';
import { DialogFrame } from '../../shared/dialog';
import { parseBytes } from '../../shared/format';
import { PathPicker, PathPurpose } from '../../shared/path-picker';
import { Toggle } from '../../shared/toggle';

/** The reserve as parseBytes reads it back, to the byte. */
function reserveText(bytes: bigint): string {
  for (const [unit, size] of [
    ['TB', 1_000_000_000_000n],
    ['GB', 1_000_000_000n],
    ['MB', 1_000_000n],
  ] as const) {
    if (bytes >= size && bytes % size === 0n) {
      return `${bytes / size} ${unit}`;
    }
  }
  return bytes ? `${bytes} B` : '';
}

/** Adds a storage location, or changes one. */
@Component({
  selector: 'app-storage-dialog',
  imports: [DialogFrame, FormsModule, PathPicker, Toggle],
  template: `
    <app-dialog-frame
      [title]="location ? 'Edit ' + location.displayName : 'Add a storage location'"
    >
      <form id="storage-form" class="flex flex-col gap-4" (submit)="save($event)">
        @if (error()) {
          <p class="field-error" role="alert">{{ error() }}</p>
        }
        @if (!location) {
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
          <input class="input" name="displayName" [value]="location?.displayName ?? ''" />
          @if (problem('displayName'); as p) {
            <span class="field-error">{{ p }}</span>
          }
        </label>
        <app-path-picker
          label="Folder for transcodes"
          [purpose]="purpose"
          [error]="problem('path') ?? ''"
          [ngModel]="path()"
          (ngModelChange)="path.set($event)"
          [ngModelOptions]="{ standalone: true }"
        />
        @if (blocked()) {
          <p class="rounded border border-danger/40 bg-danger/12 px-3 py-2 text-xs" role="alert">
            This folder cannot be used for transcodes. Choose a folder of its own, outside every
            library: what is written inside a library would be scanned as new media.
          </p>
        }
        <label class="field w-48">
          <span class="field-label">Keep free</span>
          <input class="input" name="reserved" placeholder="50 GB" [value]="reserved" />
          <span class="field-hint">Space the server leaves alone.</span>
          @if (problem('reservedBytes'); as p) {
            <span class="field-error">{{ p }}</span>
          }
        </label>
        <app-toggle [checked]="enabled()" (checkedChange)="enabled.set($event)">
          New transcodes may be put here
        </app-toggle>
        <app-toggle [checked]="isDefault()" (checkedChange)="isDefault.set($event)">
          The default location
        </app-toggle>
      </form>
      <ng-container actions>
        <button type="button" class="btn" (click)="ref.close()">Cancel</button>
        <button
          type="submit"
          form="storage-form"
          class="btn btn-primary"
          [disabled]="busy() || blocked()"
        >
          {{ location ? 'Save' : 'Add' }}
        </button>
      </ng-container>
    </app-dialog-frame>
  `,
})
export class StorageDialog {
  private readonly api = inject(ApiClient);
  protected readonly ref = inject<DialogRef<boolean>>(DialogRef);
  /** The location being changed; none for a new one. */
  protected readonly location = inject<StorageLocation | null>(DIALOG_DATA);
  private readonly picker = viewChild(PathPicker);

  protected readonly purpose = PathPurpose.STORAGE_LOCATION;
  protected readonly reserved = reserveText(this.location?.reservedBytes ?? 0n);
  protected readonly path = signal(this.location?.path ?? '');
  protected readonly enabled = signal(this.location?.enabled ?? true);
  protected readonly isDefault = signal(this.location?.isDefault ?? false);
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  private readonly failure = signal<ApiError | null>(null);
  private readonly badReserve = signal(false);

  /** The folder was checked and found unfit. */
  protected blocked(): boolean {
    return this.picker()?.invalid() ?? false;
  }

  protected problem(field: string): string | undefined {
    if (field === 'reservedBytes' && this.badReserve()) {
      return 'Write a size such as 50 GB.';
    }
    return this.failure()?.violation(field);
  }

  protected async save(event: Event): Promise<void> {
    event.preventDefault();
    const form = new FormData(event.target as HTMLFormElement);
    const text = (name: string) => ((form.get(name) as string | null) ?? '').trim();
    const reserved = text('reserved') ? parseBytes(text('reserved')) : 0;
    this.badReserve.set(reserved === null);
    this.error.set('');
    this.failure.set(null);
    if (reserved === null) {
      return;
    }
    const value = {
      displayName: text('displayName'),
      path: this.path().trim(),
      enabled: this.enabled(),
      isDefault: this.isDefault(),
      reservedBytes: BigInt(Math.round(reserved)),
    };
    this.busy.set(true);
    try {
      const location = this.location;
      if (location) {
        const changed = [
          value.displayName !== location.displayName && 'displayName',
          value.path !== location.path && 'path',
          value.enabled !== location.enabled && 'enabled',
          value.isDefault !== location.isDefault && 'isDefault',
          text('reserved') !== this.reserved && 'reservedBytes',
        ].filter((field) => field !== false);
        if (changed.length) {
          await this.api.patch(
            StorageLocationSchema,
            url`/v1/storageLocations/${location.id}`,
            { ...value, etag: location.etag },
            changed,
          );
        }
      } else {
        await this.api.post(
          StorageLocationSchema,
          '/v1/storageLocations',
          { schema: StorageLocationSchema, value },
          { query: { id: text('id') } },
        );
      }
      this.ref.close(true);
    } catch (error) {
      this.failure.set(error instanceof ApiError ? error : null);
      this.error.set(
        error instanceof ApiError && error.status === 'ABORTED'
          ? 'The location was changed meanwhile. Close this and edit it again.'
          : errorMessage(error),
      );
    } finally {
      this.busy.set(false);
    }
  }
}
