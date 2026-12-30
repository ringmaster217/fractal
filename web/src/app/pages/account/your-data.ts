import { Component, DestroyRef, inject, signal } from '@angular/core';
import { anyUnpack, EmptySchema } from '@bufbuild/protobuf/wkt';
import {
  type Export,
  Export_State,
  ExportSchema,
  file_fractal_v1_export,
} from '@gen/fractal/v1/export_pb';
import { OperationSchema } from '@gen/fractal/v1/operation_pb';

import { ApiClient, url } from '../../core/api/client';
import { register } from '../../core/api/decode';
import { errorMessage } from '../../core/api/errors';
import { finished } from '../../core/api/operations';
import { formatBytes } from '../../shared/format';

register(file_fractal_v1_export);

/** An archive of what the server holds about one. */
@Component({
  selector: 'app-account-data',
  template: `
    <div class="flex max-w-lg flex-col gap-3">
      <p class="text-xs text-muted">
        Make an archive of your account and watch history, to keep or to take to another server.
        Media files are not part of it.
      </p>
      @if (error()) {
        <p class="field-error" role="alert">{{ error() }}</p>
      }
      <div class="flex gap-2">
        <button type="button" class="btn btn-primary" [disabled]="busy()" (click)="make()">
          {{ busy() ? 'Working…' : 'Export my data' }}
        </button>
        @if (made(); as archive) {
          <button type="button" class="btn" (click)="download(archive)">
            Download ({{ bytes(archive.sizeBytes) }})
          </button>
        }
      </div>
    </div>
  `,
})
export class YourData {
  private readonly api = inject(ApiClient);

  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly made = signal<Export | null>(null);
  protected readonly bytes = formatBytes;
  private gone = false;

  constructor() {
    inject(DestroyRef).onDestroy(() => (this.gone = true));
  }

  protected async make(): Promise<void> {
    this.busy.set(true);
    this.error.set('');
    this.made.set(null);
    try {
      const operation = await this.api.post(OperationSchema, '/v1/users/me:exportData', {
        schema: EmptySchema,
        value: {},
      });
      const done = await finished(this.api, operation, () => this.gone);
      if (done?.result.case === 'error') {
        this.error.set(done.result.value.message);
      } else if (done?.result.case === 'response') {
        const archive = anyUnpack(done.result.value, ExportSchema);
        if (archive?.state === Export_State.FAILED) {
          this.error.set(archive.error?.message ?? 'The export failed.');
        } else {
          this.made.set(archive ?? null);
        }
      }
    } catch (error) {
      this.error.set(errorMessage(error));
    } finally {
      this.busy.set(false);
    }
  }

  /** Fetched with the token, which a plain link cannot send, then saved. */
  protected async download(archive: Export): Promise<void> {
    try {
      const response = await this.api.raw(url`/v1/exports/${archive.id}/content`);
      const link = document.createElement('a');
      link.href = URL.createObjectURL(await response.blob());
      link.download = 'fractal-my-data.tar.zst';
      link.click();
      setTimeout(() => URL.revokeObjectURL(link.href));
    } catch (error) {
      this.error.set(errorMessage(error));
    }
  }
}
