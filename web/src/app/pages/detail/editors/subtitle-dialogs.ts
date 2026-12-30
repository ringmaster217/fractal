import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { Component, inject, signal } from '@angular/core';
import {
  GenerateSubtitlesFromTranscriptRequestSchema,
  type SubtitleTrack,
  SubtitleTrackSchema,
  UploadSubtitleTrackRequestSchema,
} from '@gen/fractal/v1/subtitle_pb';

import { ApiClient, url } from '../../../core/api/client';
import { ApiError, errorMessage } from '../../../core/api/errors';
import { DialogFrame } from '../../../shared/dialog';
import { type ItemRef } from './target';

/** What the dialogs that make or change a track share. */
abstract class TrackDialog {
  protected readonly api = inject(ApiClient);
  protected readonly ref = inject<DialogRef<SubtitleTrack>>(DialogRef);
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  private readonly failure = signal<ApiError | null>(null);

  protected problem(field: string): string | undefined {
    return this.failure()?.violation(field);
  }

  protected async run(event: Event, send: (form: FormData) => Promise<SubtitleTrack>) {
    event.preventDefault();
    this.error.set('');
    this.failure.set(null);
    this.busy.set(true);
    try {
      this.ref.close(await send(new FormData(event.target as HTMLFormElement)));
    } catch (error) {
      this.failure.set(error instanceof ApiError ? error : null);
      this.error.set(errorMessage(error));
    } finally {
      this.busy.set(false);
    }
  }
}

const text = (form: FormData, name: string) => ((form.get(name) as string | null) ?? '').trim();

export interface UploadRequest {
  item: ItemRef;
  /** Whether there is a transcript to align with. */
  canAlign: boolean;
}

@Component({
  selector: 'app-subtitle-upload-dialog',
  imports: [DialogFrame],
  template: `
    <app-dialog-frame title="Add subtitles">
      <form id="upload-form" class="flex flex-col gap-4" (submit)="save($event)">
        @if (error()) {
          <p class="field-error" role="alert">{{ error() }}</p>
        }
        <label class="field">
          <span class="field-label">From</span>
          <select
            class="input"
            name="from"
            (change)="fromWeb.set($any($event.target).value === 'web')"
          >
            <option value="file">A file on this computer</option>
            <option value="web">A web address</option>
          </select>
        </label>
        @if (fromWeb()) {
          <label class="field">
            <span class="field-label">Address</span>
            <input class="input" name="sourceUri" type="url" required placeholder="https://…" />
            <span class="field-hint">The server fetches it. It may be up to 2 MiB.</span>
          </label>
        } @else {
          <label class="field">
            <span class="field-label">File</span>
            <input
              class="input"
              name="file"
              type="file"
              required
              accept=".srt,.vtt,.ass,.ssa,.ttml,.xml"
            />
            <span class="field-hint">SRT, WebVTT, ASS, SSA or TTML, up to 16 MiB.</span>
          </label>
        }
        <label class="field w-40">
          <span class="field-label">Language code</span>
          <input class="input" name="languageCode" required placeholder="en" />
          @if (problem('languageCode'); as p) {
            <span class="field-error">{{ p }}</span>
          }
        </label>
        <label class="field">
          <span class="field-label">Name</span>
          <input class="input" name="displayLabel" />
          <span class="field-hint">Leave empty to have it named after its language.</span>
        </label>
        <div class="flex flex-col gap-1.5 text-xs">
          <label class="flex items-center gap-2">
            <input type="checkbox" class="accent-accent" name="isHearingImpaired" />
            For the deaf and hard of hearing
          </label>
          <label class="flex items-center gap-2">
            <input type="checkbox" class="accent-accent" name="isForced" />
            Only what the sound does not say (forced)
          </label>
          <label class="flex items-center gap-2">
            <input type="checkbox" class="accent-accent" name="isDefault" />
            Default for its language
          </label>
          @if (data.canAlign) {
            <label class="flex items-center gap-2">
              <input type="checkbox" class="accent-accent" name="autoAlign" checked />
              Align it with the transcript
            </label>
          }
        </div>
      </form>
      <ng-container actions>
        <button type="button" class="btn" (click)="ref.close()">Cancel</button>
        <button type="submit" form="upload-form" class="btn btn-primary" [disabled]="busy()">
          {{ busy() ? 'Adding…' : 'Add' }}
        </button>
      </ng-container>
    </app-dialog-frame>
  `,
})
export class SubtitleUploadDialog extends TrackDialog {
  protected readonly data = inject<UploadRequest>(DIALOG_DATA);
  protected readonly fromWeb = signal(false);

  protected save(event: Event): Promise<void> {
    return this.run(event, (form) => {
      const metadata = {
        languageCode: text(form, 'languageCode'),
        displayLabel: text(form, 'displayLabel'),
        isForced: form.has('isForced'),
        isHearingImpaired: form.has('isHearingImpaired'),
        isDefault: form.has('isDefault'),
        autoAlign: form.has('autoAlign'),
      };
      const path = `${this.data.item.path}/subtitles`;
      const sourceUri = text(form, 'sourceUri');
      // The server fetches from an address when asked in JSON; a file is a part.
      if (sourceUri) {
        return this.api.post(SubtitleTrackSchema, path, {
          schema: UploadSubtitleTrackRequestSchema,
          value: { ...metadata, source: { case: 'sourceUri', value: sourceUri } },
        });
      }
      const body = new FormData();
      body.set('metadata', new Blob([JSON.stringify(metadata)], { type: 'application/json' }));
      body.set('file', form.get('file') as File);
      return this.api.upload(SubtitleTrackSchema, path, body);
    });
  }
}

export interface DetailsRequest {
  item: ItemRef;
  track: SubtitleTrack;
}

@Component({
  selector: 'app-subtitle-details-dialog',
  imports: [DialogFrame],
  template: `
    <app-dialog-frame title="Subtitle details">
      <form id="details-form" class="flex flex-col gap-4" (submit)="save($event)">
        @if (error()) {
          <p class="field-error" role="alert">{{ error() }}</p>
        }
        <label class="field w-40">
          <span class="field-label">Language code</span>
          <input class="input" name="languageCode" required [value]="track.languageCode" />
          @if (problem('languageCode'); as p) {
            <span class="field-error">{{ p }}</span>
          }
        </label>
        <label class="field">
          <span class="field-label">Name</span>
          <input class="input" name="displayLabel" [value]="track.displayLabel" />
          <span class="field-hint">Leave empty to have it named after its language.</span>
        </label>
        <div class="flex flex-col gap-1.5 text-xs">
          <label class="flex items-center gap-2">
            <input
              type="checkbox"
              class="accent-accent"
              name="isHearingImpaired"
              [checked]="track.isHearingImpaired"
            />
            For the deaf and hard of hearing
          </label>
          <label class="flex items-center gap-2">
            <input
              type="checkbox"
              class="accent-accent"
              name="isForced"
              [checked]="track.isForced"
            />
            Only what the sound does not say (forced)
          </label>
          <label class="flex items-center gap-2">
            <input
              type="checkbox"
              class="accent-accent"
              name="isDefault"
              [checked]="track.isDefault"
            />
            Default for its language
          </label>
        </div>
      </form>
      <ng-container actions>
        <button type="button" class="btn" (click)="ref.close()">Cancel</button>
        <button type="submit" form="details-form" class="btn btn-primary" [disabled]="busy()">
          Save
        </button>
      </ng-container>
    </app-dialog-frame>
  `,
})
export class SubtitleDetailsDialog extends TrackDialog {
  private readonly data = inject<DetailsRequest>(DIALOG_DATA);
  protected readonly track = this.data.track;

  protected save(event: Event): Promise<void> {
    return this.run(event, (form) => {
      const value = {
        languageCode: text(form, 'languageCode'),
        displayLabel: text(form, 'displayLabel'),
        isForced: form.has('isForced'),
        isHearingImpaired: form.has('isHearingImpaired'),
        isDefault: form.has('isDefault'),
      };
      const mask = (Object.keys(value) as (keyof typeof value)[]).filter(
        (key) => value[key] !== this.track[key],
      );
      if (!mask.length) {
        return Promise.resolve(this.track);
      }
      return this.api.patch(
        SubtitleTrackSchema,
        `${this.data.item.path}${url`/subtitles/${this.track.id}`}`,
        { ...value, etag: this.track.etag },
        mask,
      );
    });
  }
}

@Component({
  selector: 'app-subtitle-generate-dialog',
  imports: [DialogFrame],
  template: `
    <app-dialog-frame title="Make subtitles from the transcript">
      <form id="generate-form" class="flex flex-col gap-4" (submit)="save($event)">
        @if (error()) {
          <p class="field-error" role="alert">{{ error() }}</p>
        }
        <label class="field">
          <span class="field-label">Name</span>
          <input class="input" name="displayLabel" />
          <span class="field-hint">Leave empty to have it named after its language.</span>
        </label>
        <label class="field w-48">
          <span class="field-label">Characters in a line</span>
          <input class="input" name="maxLineLength" type="number" min="16" max="100" value="42" />
          @if (problem('maxLineLength'); as p) {
            <span class="field-error">{{ p }}</span>
          }
        </label>
        <label class="field w-48">
          <span class="field-label">Lines on screen</span>
          <input class="input" name="maxLinesPerCue" type="number" min="1" max="4" value="2" />
          @if (problem('maxLinesPerCue'); as p) {
            <span class="field-error">{{ p }}</span>
          }
        </label>
      </form>
      <ng-container actions>
        <button type="button" class="btn" (click)="ref.close()">Cancel</button>
        <button type="submit" form="generate-form" class="btn btn-primary" [disabled]="busy()">
          Make subtitles
        </button>
      </ng-container>
    </app-dialog-frame>
  `,
})
export class SubtitleGenerateDialog extends TrackDialog {
  private readonly data = inject<{ item: ItemRef }>(DIALOG_DATA);

  protected save(event: Event): Promise<void> {
    return this.run(event, (form) =>
      this.api.post(SubtitleTrackSchema, `${this.data.item.path}:generateSubtitles`, {
        schema: GenerateSubtitlesFromTranscriptRequestSchema,
        value: {
          displayLabel: text(form, 'displayLabel'),
          maxLineLength: Number(text(form, 'maxLineLength')) || 0,
          maxLinesPerCue: Number(text(form, 'maxLinesPerCue')) || 0,
        },
      }),
    );
  }
}
