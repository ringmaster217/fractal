import { DatePipe } from '@angular/common';
import { Component, DestroyRef, inject, signal } from '@angular/core';
import { timestampDate, type Timestamp } from '@bufbuild/protobuf/wkt';
import {
  type Export,
  Export_State as State,
  ListExportsResponseSchema,
} from '@gen/fractal/v1/export_pb';

import { ApiClient, url } from '../../core/api/client';
import { errorMessage } from '../../core/api/errors';
import { Dialogs } from '../../shared/dialog';
import { formatBytes } from '../../shared/format';
import { StateTag } from '../../shared/state-tag';
import { Toasts } from '../../shared/toasts';
import { Loaded } from '../detail/resource';
import { ExportDialog } from './export-dialog';
import { ImportPanel } from './import-panel';
import { described, scopeLabel } from './transfer-data';

const AGAIN_WHILE_RUNNING_MS = 2000;

/** Taking the server's records elsewhere, and bringing them in. */
@Component({
  selector: 'app-export',
  imports: [DatePipe, ImportPanel, StateTag],
  templateUrl: './export.html',
})
export class ExportPage {
  private readonly api = inject(ApiClient);
  private readonly dialogs = inject(Dialogs);
  private readonly toasts = inject(Toasts);

  protected readonly data = new Loaded<Export[]>();
  /** The export being downloaded. */
  protected readonly fetching = signal('');
  protected readonly bytes = formatBytes;
  protected readonly counts = described;
  private timer?: ReturnType<typeof setTimeout>;
  private gone = false;

  constructor() {
    inject(DestroyRef).onDestroy(() => {
      this.gone = true;
      clearTimeout(this.timer);
    });
    void this.load();
  }

  protected async load(): Promise<void> {
    clearTimeout(this.timer);
    await this.data.load(async () => {
      const response = await this.api.get(ListExportsResponseSchema, '/v1/exports', {
        query: { pageSize: 100 },
      });
      return response.exports;
    });
    if (!this.gone && this.data.value()?.some((e) => e.state === State.RUNNING)) {
      this.timer = setTimeout(() => void this.load(), AGAIN_WHILE_RUNNING_MS);
    }
  }

  protected state(made: Export): string {
    return State[made.state];
  }

  protected ready(made: Export): boolean {
    return made.state === State.SUCCEEDED;
  }

  protected contents(made: Export): string {
    return made.scopes.map(scopeLabel).join(', ');
  }

  protected date(at: Timestamp | undefined): Date | null {
    return at ? timestampDate(at) : null;
  }

  protected add(): void {
    this.dialogs
      .open<boolean>(ExportDialog, undefined, '34rem')
      .closed.subscribe(() => void this.load());
  }

  /** Fetched with the token, which a plain link cannot send, then saved. */
  protected async download(made: Export): Promise<void> {
    this.fetching.set(made.id);
    try {
      const response = await this.api.raw(url`/v1/exports/${made.id}/content`);
      const link = document.createElement('a');
      link.href = URL.createObjectURL(await response.blob());
      const day = this.date(made.createTime)?.toISOString().slice(0, 10) ?? made.id;
      link.download = `fractal-export-${day}.tar.zst`;
      link.click();
      setTimeout(() => URL.revokeObjectURL(link.href));
    } catch (error) {
      this.toasts.show(errorMessage(error), 'error');
    } finally {
      this.fetching.set('');
    }
  }

  protected async remove(made: Export): Promise<void> {
    const sure = await this.dialogs.confirm({
      title: 'Delete this export?',
      message: 'The archive is removed from the server. Copies you downloaded stay.',
      confirm: 'Delete export',
      danger: true,
    });
    if (!sure) {
      return;
    }
    try {
      await this.api.delete(url`/v1/exports/${made.id}`);
      this.toasts.show('Deleted.', 'success');
    } catch (error) {
      this.toasts.show(errorMessage(error), 'error');
    }
    await this.load();
  }
}
