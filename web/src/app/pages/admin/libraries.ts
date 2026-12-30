import { DatePipe } from '@angular/common';
import { Component, DestroyRef, inject, signal } from '@angular/core';
import { anyUnpack, timestampDate } from '@bufbuild/protobuf/wkt';
import {
  type Library,
  Library_ContentType as ContentType,
  Library_ScanState as ScanState,
  LibrarySchema,
  ListLibrariesResponseSchema,
  type ScanLibraryMetadata,
  ScanLibraryMetadataSchema,
  file_fractal_v1_library,
} from '@gen/fractal/v1/library_pb';
import { OperationSchema } from '@gen/fractal/v1/operation_pb';

import { decode, register } from '../../core/api/decode';
import { ApiClient, url } from '../../core/api/client';
import { errorMessage } from '../../core/api/errors';
import { Events, type ServerEvent } from '../../core/events';
import { Dialogs } from '../../shared/dialog';
import { relativeTime } from '../../shared/format';
import { Actions, type MenuAction } from '../../shared/menu';
import { Progress } from '../../shared/progress';
import { StateTag } from '../../shared/state-tag';
import { Toasts } from '../../shared/toasts';
import { Loaded } from '../detail/resource';
import { LibraryDialog } from './library-dialog';

register(file_fractal_v1_library);

/** The libraries: the folders of media the server catalogs. */
@Component({
  selector: 'app-libraries',
  imports: [Actions, DatePipe, Progress, StateTag],
  templateUrl: './libraries.html',
})
export class Libraries {
  private readonly api = inject(ApiClient);
  private readonly dialogs = inject(Dialogs);
  private readonly toasts = inject(Toasts);

  protected readonly data = new Loaded<Library[]>();
  /** How far the scans that are running have got, by library. */
  protected readonly scans = signal(new Map<string, ScanLibraryMetadata>());

  constructor() {
    const stop = inject(Events).watch(['libraries'], {
      resync: () => void this.load(),
      event: (event) => this.apply(event),
    });
    inject(DestroyRef).onDestroy(stop);
    void this.load();
  }

  protected async load(): Promise<void> {
    await this.data.load(async () => {
      const response = await this.api.get(ListLibrariesResponseSchema, '/v1/libraries', {
        query: { pageSize: 500, orderBy: 'displayName' },
      });
      return response.libraries;
    });
    for (const library of this.data.value() ?? []) {
      if (library.scanState === ScanState.SCANNING) {
        void this.readProgress(library);
      }
    }
  }

  private apply(event: ServerEvent): void {
    const id = event.resourceId!;
    if (event.type === 'SCAN_PROGRESS') {
      this.progress(id, decode(ScanLibraryMetadataSchema, event.payload!));
    } else if (event.type === 'RESOURCE_UPDATED' && event.resourceType === 'Library') {
      const library = decode(LibrarySchema, event.payload!);
      this.data.value.update((list) => list?.map((l) => (l.id === id ? library : l)) ?? null);
      if (library.scanState !== ScanState.SCANNING) {
        this.scans.update((scans) => {
          const next = new Map(scans);
          next.delete(id);
          return next;
        });
      }
    } else {
      void this.load();
    }
  }

  private progress(id: string, metadata: ScanLibraryMetadata): void {
    this.scans.update((scans) => new Map(scans).set(id, metadata));
  }

  /** What a scan already running has done, before the next event says. */
  private async readProgress(library: Library): Promise<void> {
    try {
      const operation = await this.api.get(
        OperationSchema,
        url`/v1/operations/${library.lastScanOperationId}`,
      );
      const metadata =
        operation.metadata && anyUnpack(operation.metadata, ScanLibraryMetadataSchema);
      if (metadata && !operation.done && !this.scans().has(library.id)) {
        this.progress(library.id, metadata);
      }
    } catch {
      // The events will say.
    }
  }

  protected type(library: Library): string {
    return library.contentType === ContentType.MOVIES ? 'Movies' : 'TV shows';
  }

  protected state(library: Library): string {
    if (library.scanState === ScanState.SCANNING) {
      return 'SCANNING';
    }
    if (library.scanState === ScanState.FAILED) {
      return 'FAILED';
    }
    return library.enabled ? 'IDLE' : 'DISABLED';
  }

  protected scanning(library: Library): boolean {
    return library.scanState === ScanState.SCANNING;
  }

  /** Of the step the scan is in: reading the files, then extracting subtitles. */
  protected percent(scan: ScanLibraryMetadata | undefined): number | null {
    if (scan?.extractionVideosTotal) {
      return (scan.extractionVideosProcessed / scan.extractionVideosTotal) * 100;
    }
    return scan?.filesDiscovered ? (scan.filesProcessed / scan.filesDiscovered) * 100 : null;
  }

  private units(library: Library, total: number): string {
    const kind = library.contentType === ContentType.MOVIES ? 'movie' : 'episode';
    return `${total} ${kind}${total === 1 ? '' : 's'}`;
  }

  protected lookedUpPercent(library: Library): number {
    return library.itemCount
      ? ((library.itemCount - library.metadataPendingCount) / library.itemCount) * 100
      : 0;
  }

  protected lookup(library: Library): string {
    const done = library.itemCount - library.metadataPendingCount;
    return `Looking up metadata: ${done} of ${this.units(library, library.itemCount)}`;
  }

  protected described(library: Library, scan: ScanLibraryMetadata): string {
    const total = scan.extractionVideosTotal;
    return [
      total
        ? `Extracting subtitles: ${scan.extractionVideosProcessed} of ${this.units(library, total)}`
        : `${scan.filesProcessed} of ${scan.filesDiscovered} files`,
      scan.itemsAdded && `${scan.itemsAdded} added`,
      scan.itemsUpdated && `${scan.itemsUpdated} updated`,
      scan.itemsRemoved && `${scan.itemsRemoved} removed`,
    ]
      .filter((part) => part)
      .join(' · ');
  }

  protected scanned(library: Library): Date | null {
    return library.lastScanTime ? timestampDate(library.lastScanTime) : null;
  }

  protected ago = relativeTime;

  protected menu(library: Library): MenuAction[] {
    return [
      { id: 'scan', label: 'Scan now', disabled: this.scanning(library) },
      { id: 'edit', label: 'Edit' },
      { id: 'remove', label: 'Delete', danger: true },
    ];
  }

  protected async act(library: Library, action: string): Promise<void> {
    if (action === 'scan') {
      await this.scan(library);
    } else if (action === 'edit') {
      this.edit(library);
    } else {
      await this.remove(library);
    }
  }

  protected add(): void {
    this.edit(null);
  }

  private edit(library: Library | null): void {
    this.dialogs
      .open<boolean, Library | null>(LibraryDialog, library, '36rem')
      .closed.subscribe((changed) => {
        if (changed) {
          void this.load();
        }
      });
  }

  private async scan(library: Library): Promise<void> {
    try {
      await this.api.post(OperationSchema, url`/v1/libraries/${library.id}:scan`);
    } catch (error) {
      this.toasts.show(errorMessage(error), 'error');
    }
    await this.load();
  }

  private async remove(library: Library): Promise<void> {
    const sure = await this.dialogs.confirm({
      title: `Delete ${library.displayName}?`,
      message:
        'Its titles leave the catalog, with their watch history, subtitles and transcoded copies. ' +
        'The media files are not touched.',
      confirm: 'Delete library',
      danger: true,
    });
    if (!sure) {
      return;
    }
    try {
      await this.api.delete(url`/v1/libraries/${library.id}`, { query: { etag: library.etag } });
      this.toasts.show('Deleted.', 'success');
    } catch (error) {
      this.toasts.show(errorMessage(error), 'error');
    }
    await this.load();
  }
}
