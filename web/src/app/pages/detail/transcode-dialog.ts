import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { Component, inject, signal } from '@angular/core';
import {
  ListTranscodeProfilesResponseSchema,
  type TranscodeProfile,
} from '@gen/fractal/v1/transcode_profile_pb';

import { ApiClient } from '../../core/api/client';
import { errorMessage } from '../../core/api/errors';
import { DialogFrame } from '../../shared/dialog';

export interface TranscodeChoice {
  profileIds: string[];
  includeTranscription?: boolean;
  includeTrickplay?: boolean;
  includeMarkerDetection?: boolean;
  priority: number;
  /** For a show or a season: leave out what is made or queued. */
  skipExisting?: boolean;
}

export interface TranscodeRequest {
  title: string;
  /** Whether it is a whole show or season. */
  many: boolean;
  /** Queues the work and says what was queued. */
  run: (choice: TranscodeChoice) => Promise<string>;
}

const EXTRAS = [
  { key: 'includeTranscription', label: 'Transcript' },
  { key: 'includeTrickplay', label: 'Seek previews' },
  { key: 'includeMarkerDetection', label: 'Intro and credits markers' },
] as const;

/** Queues a title to be transcoded. */
@Component({
  selector: 'app-transcode-dialog',
  imports: [DialogFrame],
  template: `
    <app-dialog-frame [title]="data.title">
      <form id="transcode-form" class="flex flex-col gap-4" (submit)="queue($event)">
        @if (error()) {
          <p class="field-error" role="alert">{{ error() }}</p>
        }
        <fieldset class="flex flex-col gap-1.5">
          <legend class="field-label mb-1.5">Profiles</legend>
          <label class="flex items-center gap-2 text-xs">
            <input
              type="radio"
              name="profiles"
              [checked]="!custom()"
              (change)="custom.set(false)"
            />
            The server's defaults
          </label>
          <label class="flex items-center gap-2 text-xs">
            <input type="radio" name="profiles" [checked]="custom()" (change)="custom.set(true)" />
            Choose
          </label>
          @if (custom()) {
            <div class="ml-5 flex flex-col gap-1.5">
              @for (profile of profiles(); track profile.id) {
                <label class="flex items-center gap-2 text-xs">
                  <input
                    type="checkbox"
                    name="profile"
                    [value]="profile.id"
                    (change)="toggle(profile.id, $any($event.target).checked)"
                  />
                  {{ profile.displayName }}
                </label>
              } @empty {
                <p class="text-xs text-muted">No profile is enabled.</p>
              }
            </div>
          }
        </fieldset>
        <div class="grid grid-cols-3 gap-3">
          @for (extra of extras; track extra.key) {
            <label class="field">
              <span class="field-label">{{ extra.label }}</span>
              <select
                class="input"
                [name]="extra.key"
                (change)="choose(extra.key, $any($event.target).value)"
              >
                <option value="">Default</option>
                <option value="yes">Yes</option>
                <option value="no">No</option>
              </select>
            </label>
          }
        </div>
        <label class="field w-40">
          <span class="field-label">Priority</span>
          <select class="input" name="priority" (change)="priority = +$any($event.target).value">
            <option value="10">High</option>
            <option value="0" selected>Normal</option>
            <option value="-10">Low</option>
          </select>
        </label>
        @if (data.many) {
          <label class="flex items-center gap-2 text-xs">
            <input
              type="checkbox"
              name="skipExisting"
              checked
              (change)="skipExisting = $any($event.target).checked"
            />
            Skip what is already made or queued
          </label>
        }
      </form>
      <ng-container actions>
        <button type="button" class="btn" (click)="ref.close()">Cancel</button>
        <button
          type="submit"
          form="transcode-form"
          class="btn btn-primary"
          [disabled]="busy() || (custom() && !chosen().length)"
        >
          Queue
        </button>
      </ng-container>
    </app-dialog-frame>
  `,
})
export class TranscodeDialog {
  private readonly api = inject(ApiClient);
  protected readonly data = inject<TranscodeRequest>(DIALOG_DATA);
  protected readonly ref = inject<DialogRef<string>>(DialogRef);

  protected readonly extras = EXTRAS;
  protected readonly profiles = signal<TranscodeProfile[]>([]);
  protected readonly custom = signal(false);
  protected readonly chosen = signal<string[]>([]);
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected priority = 0;
  protected skipExisting = true;
  private readonly include: Partial<TranscodeChoice> = {};

  constructor() {
    void this.api
      .get(ListTranscodeProfilesResponseSchema, '/v1/transcodeProfiles', {
        query: { pageSize: 100 },
      })
      .then((r) => this.profiles.set(r.transcodeProfiles.filter((p) => p.enabled)))
      .catch((error: unknown) => this.error.set(errorMessage(error)));
  }

  protected toggle(id: string, on: boolean): void {
    this.chosen.update((ids) => (on ? [...ids, id] : ids.filter((other) => other !== id)));
  }

  protected choose(key: (typeof EXTRAS)[number]['key'], value: string): void {
    this.include[key] = value === '' ? undefined : value === 'yes';
  }

  protected async queue(event: Event): Promise<void> {
    event.preventDefault();
    this.busy.set(true);
    this.error.set('');
    try {
      const said = await this.data.run({
        ...this.include,
        profileIds: this.custom() ? this.chosen() : [],
        priority: this.priority,
        skipExisting: this.data.many ? this.skipExisting : undefined,
      });
      this.ref.close(said);
    } catch (error) {
      this.error.set(errorMessage(error));
    } finally {
      this.busy.set(false);
    }
  }
}
