import { Component, computed, inject, input, output, signal } from '@angular/core';
import {
  ListTranscodeProfilesResponseSchema,
  type TranscodeProfile,
} from '@gen/fractal/v1/transcode_profile_pb';

import { ApiClient } from '../../core/api/client';
import { errorMessage } from '../../core/api/errors';

export interface TranscodeChoice {
  profileIds: string[];
  includeTranscription?: boolean;
  includeTrickplay?: boolean;
  includeMarkerDetection?: boolean;
  priority: number;
  /** For many titles: leave out what is made or queued. */
  skipExisting?: boolean;
}

const EXTRAS = [
  { key: 'includeTranscription', label: 'Transcript' },
  { key: 'includeTrickplay', label: 'Seek previews' },
  { key: 'includeMarkerDetection', label: 'Intro and credits markers' },
] as const;

let groups = 0;

/** What to make of a title, and how urgently. */
@Component({
  selector: 'app-transcode-options',
  host: { class: 'flex flex-col gap-4' },
  template: `
    @if (error()) {
      <p class="field-error" role="alert">{{ error() }}</p>
    }
    <fieldset class="flex flex-col gap-1.5">
      <legend class="field-label mb-1.5">Profiles</legend>
      <label class="flex items-center gap-2 text-xs">
        <input type="radio" [name]="group" [checked]="!custom()" (change)="choosing(false)" />
        The server's defaults
      </label>
      <label class="flex items-center gap-2 text-xs">
        <input type="radio" [name]="group" [checked]="custom()" (change)="choosing(true)" />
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
                [checked]="chosen().includes(profile.id)"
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
            (change)="include(extra.key, $any($event.target).value)"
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
      <select class="input" name="priority" (change)="priority(+$any($event.target).value)">
        <option value="10">High</option>
        <option value="0" selected>Normal</option>
        <option value="-10">Low</option>
      </select>
    </label>
    @if (many()) {
      <label class="flex items-center gap-2 text-xs">
        <input
          type="checkbox"
          name="skipExisting"
          [checked]="skipExisting()"
          (change)="skip($any($event.target).checked)"
        />
        Skip what is already made or queued
      </label>
    }
  `,
})
export class TranscodeOptions {
  private readonly api = inject(ApiClient);

  /** Whether it is more than one title. */
  readonly many = input(false);
  /** Something was chosen: choice() and incomplete() say what. */
  readonly changed = output<void>();

  protected readonly extras = EXTRAS;
  protected readonly group = `profiles-${++groups}`;
  protected readonly profiles = signal<TranscodeProfile[]>([]);
  protected readonly custom = signal(false);
  protected readonly chosen = signal<string[]>([]);
  protected readonly skipExisting = signal(true);
  protected readonly error = signal('');
  private readonly urgency = signal(0);
  private readonly included = signal<Partial<TranscodeChoice>>({});

  /** Profiles were to be chosen, and none was. */
  readonly incomplete = computed(() => this.custom() && !this.chosen().length);
  readonly choice = computed<TranscodeChoice>(() => ({
    ...this.included(),
    profileIds: this.custom() ? this.chosen() : [],
    priority: this.urgency(),
    skipExisting: this.many() ? this.skipExisting() : undefined,
  }));

  constructor() {
    void this.api
      .get(ListTranscodeProfilesResponseSchema, '/v1/transcodeProfiles', {
        query: { pageSize: 100 },
      })
      .then((r) => this.profiles.set(r.transcodeProfiles.filter((p) => p.enabled)))
      .catch((error: unknown) => this.error.set(errorMessage(error)));
  }

  protected choosing(custom: boolean): void {
    this.custom.set(custom);
    this.changed.emit();
  }

  protected toggle(id: string, on: boolean): void {
    this.chosen.update((ids) => (on ? [...ids, id] : ids.filter((other) => other !== id)));
    this.changed.emit();
  }

  protected include(key: (typeof EXTRAS)[number]['key'], value: string): void {
    this.included.update((i) => ({ ...i, [key]: value === '' ? undefined : value === 'yes' }));
    this.changed.emit();
  }

  protected priority(value: number): void {
    this.urgency.set(value);
    this.changed.emit();
  }

  protected skip(on: boolean): void {
    this.skipExisting.set(on);
    this.changed.emit();
  }
}
