import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import {
  Component,
  DestroyRef,
  ElementRef,
  forwardRef,
  inject,
  input,
  signal,
  viewChild,
} from '@angular/core';
import { type ControlValueAccessor, NG_VALUE_ACCESSOR } from '@angular/forms';
import {
  BrowseFilesystemResponseSchema,
  type FilesystemEntry,
  FilesystemEntry_Type,
  ListFilesystemRootsResponseSchema,
  ValidateFilesystemPathRequest_Purpose,
  type ValidateFilesystemPathResponse,
  ValidateFilesystemPathResponse_Suitability,
  ValidateFilesystemPathResponseSchema,
} from '@gen/fractal/v1/filesystem_pb';

import { ApiClient } from '../core/api/client';
import { errorMessage } from '../core/api/errors';
import { DialogFrame, Dialogs } from './dialog';
import { formatBytes } from './format';
import { Icon } from './icon';

export { ValidateFilesystemPathRequest_Purpose as PathPurpose };

/** Picks a folder of the server by looking through those it may use. */
@Component({
  selector: 'app-browse-dialog',
  imports: [DialogFrame, Icon],
  template: `
    <app-dialog-frame title="Choose a folder">
      <p class="mb-2 truncate font-mono text-xs text-muted" aria-live="polite">
        {{ path() || 'Folders the server may use' }}
      </p>
      @if (error()) {
        <p class="field-error mb-2" role="alert">{{ error() }}</p>
      }
      <ul
        #list
        class="h-64 overflow-y-auto rounded border border-line"
        [attr.aria-busy]="loading()"
      >
        @if (path()) {
          <li>
            <button type="button" class="menu-item" (click)="open(parent())">
              <app-icon name="up" [size]="14" /> Up
            </button>
          </li>
        }
        @for (entry of folders(); track entry.path) {
          <li>
            <button
              type="button"
              class="menu-item disabled:opacity-50"
              [disabled]="!entry.readable"
              (click)="open(entry.path)"
            >
              <app-icon name="folder" [size]="14" />
              <span class="truncate">{{ path() ? entry.name : entry.path }}</span>
            </button>
          </li>
        } @empty {
          @if (!loading()) {
            <li class="px-3 py-2 text-muted">
              {{ path() ? 'No folders inside.' : 'The server has no folders it may use.' }}
            </li>
          }
        }
        @if (nextPage()) {
          <li><button type="button" class="menu-item" (click)="more()">Show more</button></li>
        }
      </ul>
      <ng-container actions>
        <button type="button" class="btn" (click)="ref.close()">Cancel</button>
        <button
          type="button"
          class="btn btn-primary"
          [disabled]="!path()"
          (click)="ref.close(path())"
        >
          Choose this folder
        </button>
      </ng-container>
    </app-dialog-frame>
  `,
})
export class BrowseDialog {
  private readonly api = inject(ApiClient);
  protected readonly ref = inject<DialogRef<string>>(DialogRef);
  private readonly list = viewChild<ElementRef<HTMLElement>>('list');

  protected readonly path = signal('');
  protected readonly parent = signal('');
  protected readonly folders = signal<FilesystemEntry[]>([]);
  protected readonly nextPage = signal('');
  protected readonly loading = signal(false);
  protected readonly error = signal('');

  constructor() {
    void this.open(inject<{ path: string }>(DIALOG_DATA).path, true);
  }

  /** Lists a folder, or the roots for "". */
  protected async open(path: string, first = false): Promise<void> {
    this.loading.set(true);
    this.error.set('');
    try {
      if (path) {
        const listing = await this.browse(path);
        this.path.set(listing.path);
        this.parent.set(listing.parentPath);
        this.folders.set(listing.entries.filter(isFolder));
        this.nextPage.set(listing.nextPageToken);
      } else {
        const { roots } = await this.api.get(
          ListFilesystemRootsResponseSchema,
          '/v1/filesystem:listRoots',
        );
        this.path.set('');
        this.folders.set(roots);
        this.nextPage.set('');
      }
      if (!first) {
        setTimeout(() => this.list()?.nativeElement.querySelector('button')?.focus());
      }
    } catch (error) {
      if (first && path) {
        // What was typed is no folder that can be listed: start at the top.
        await this.open('', true);
        return;
      }
      this.error.set(errorMessage(error));
    } finally {
      this.loading.set(false);
    }
  }

  protected async more(): Promise<void> {
    try {
      const listing = await this.browse(this.path(), this.nextPage());
      this.folders.update((list) => [...list, ...listing.entries.filter(isFolder)]);
      this.nextPage.set(listing.nextPageToken);
    } catch (error) {
      this.error.set(errorMessage(error));
    }
  }

  private browse(path: string, pageToken?: string) {
    return this.api.get(BrowseFilesystemResponseSchema, '/v1/filesystem:browse', {
      query: { path, pageSize: 200, pageToken },
    });
  }
}

function isFolder(entry: FilesystemEntry): boolean {
  return entry.type === FilesystemEntry_Type.DIRECTORY;
}

const VALIDATE_AFTER_MS = 400;

let pickers = 0;

/**
 * A folder of the server: typed or browsed to, and checked for its purpose as
 * it changes. Needs SERVER_MANAGE.
 */
@Component({
  selector: 'app-path-picker',
  imports: [Icon],
  providers: [
    { provide: NG_VALUE_ACCESSOR, useExisting: forwardRef(() => PathPicker), multi: true },
  ],
  host: { class: 'field' },
  template: `
    <label class="field-label" [for]="id">{{ label() }}</label>
    <div class="flex gap-2">
      <input
        class="input font-mono"
        type="text"
        autocomplete="off"
        autocapitalize="none"
        spellcheck="false"
        [id]="id"
        [value]="value()"
        [disabled]="disabled()"
        [attr.aria-invalid]="invalid() || !!error()"
        [attr.aria-describedby]="id + '-messages'"
        (input)="typed($any($event.target).value)"
        (blur)="touched()"
      />
      <button type="button" class="btn shrink-0" [disabled]="disabled()" (click)="browse()">
        <app-icon name="folder" [size]="14" /> Browse…
      </button>
    </div>
    <div [id]="id + '-messages'" aria-live="polite">
      @if (error()) {
        <p class="field-error">{{ error() }}</p>
      }
      @if (problem()) {
        <p class="field-error">{{ problem() }}</p>
      }
      @for (issue of checked()?.issues; track issue.code) {
        <p [class]="issue.severity === errorSeverity ? 'field-error' : 'text-xs text-warn'">
          {{ issue.message }}
        </p>
      }
      @if (space()) {
        <p class="field-hint">{{ space() }}</p>
      }
    </div>
  `,
})
export class PathPicker implements ControlValueAccessor {
  private readonly api = inject(ApiClient);
  private readonly dialogs = inject(Dialogs);

  readonly label = input.required<string>();
  readonly purpose = input.required<ValidateFilesystemPathRequest_Purpose>();
  /** What the server said of this field when the form was sent. */
  readonly error = input('');

  protected readonly id = `path-${++pickers}`;
  protected readonly errorSeverity = ValidateFilesystemPathResponse_Suitability.ERROR;
  protected readonly value = signal('');
  protected readonly disabled = signal(false);
  protected readonly checked = signal<ValidateFilesystemPathResponse | null>(null);
  /** Why the path could not be checked at all. */
  protected readonly problem = signal('');

  private changed: (value: string) => void = () => undefined;
  protected touched: () => void = () => undefined;
  private timer?: ReturnType<typeof setTimeout>;
  private asked = 0;

  constructor() {
    inject(DestroyRef).onDestroy(() => clearTimeout(this.timer));
  }

  /** Whether the check found the path unfit. */
  invalid(): boolean {
    return this.problem() !== '' || this.checked()?.suitability === this.errorSeverity;
  }

  protected space(): string {
    const checked = this.checked();
    if (this.purpose() === ValidateFilesystemPathRequest_Purpose.LIBRARY || !checked?.totalBytes) {
      return '';
    }
    return `${formatBytes(checked.availableBytes)} free of ${formatBytes(checked.totalBytes)}`;
  }

  protected typed(value: string): void {
    this.set(value);
    clearTimeout(this.timer);
    this.timer = setTimeout(() => void this.validate(), VALIDATE_AFTER_MS);
  }

  protected async browse(): Promise<void> {
    const ref = this.dialogs.open<string, { path: string }>(
      BrowseDialog,
      { path: this.value() },
      '32rem',
    );
    ref.closed.subscribe((chosen) => {
      if (chosen) {
        this.set(chosen);
        void this.validate();
      }
    });
  }

  private set(value: string): void {
    this.value.set(value);
    this.checked.set(null);
    this.problem.set('');
    this.changed(value);
  }

  private async validate(): Promise<void> {
    clearTimeout(this.timer);
    const path = this.value();
    const asked = ++this.asked;
    if (!path) {
      return;
    }
    try {
      const checked = await this.api.get(
        ValidateFilesystemPathResponseSchema,
        '/v1/filesystem:validate',
        { query: { path, purpose: ValidateFilesystemPathRequest_Purpose[this.purpose()] } },
      );
      // An answer about what has since been retyped is of no use.
      if (asked === this.asked && path === this.value()) {
        this.checked.set(checked);
      }
    } catch (error) {
      if (asked === this.asked && path === this.value()) {
        this.problem.set(errorMessage(error));
      }
    }
  }

  writeValue(value: string | null): void {
    this.value.set(value ?? '');
    this.checked.set(null);
    this.problem.set('');
  }

  registerOnChange(fn: (value: string) => void): void {
    this.changed = fn;
  }

  registerOnTouched(fn: () => void): void {
    this.touched = fn;
  }

  setDisabledState(disabled: boolean): void {
    this.disabled.set(disabled);
  }
}
