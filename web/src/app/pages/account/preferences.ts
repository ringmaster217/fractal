import { Component, computed, inject, signal } from '@angular/core';
import { type UserPreferences, UserSchema } from '@gen/fractal/v1/user_pb';

import { ApiClient } from '../../core/api/client';
import { ApiError, errorMessage } from '../../core/api/errors';
import { Auth } from '../../core/auth/auth';
import { formatBitrate, languageName } from '../../shared/format';
import { Toasts } from '../../shared/toasts';

const BITRATES = [20_000_000, 10_000_000, 8_000_000, 5_000_000, 3_000_000, 1_500_000];

/** Offered as suggestions: any BCP-47 code may be typed. */
const LANGUAGES = [
  'en',
  'de',
  'es',
  'fr',
  'hi',
  'it',
  'ja',
  'ko',
  'nl',
  'pl',
  'pt',
  'ru',
  'sv',
  'zh',
];

/**
 * How titles play for this user: every field of UserPreferences but
 * interface_language, which there is nothing to choose for while the interface
 * is only in English. It is left as it is.
 */
@Component({
  selector: 'app-account-preferences',
  template: `
    @if (preferences(); as current) {
      <form class="flex max-w-lg flex-col gap-5" (submit)="save($event)">
        @if (error()) {
          <p class="field-error" role="alert">{{ error() }}</p>
        }
        <datalist id="languages">
          @for (code of languages; track code) {
            <option [value]="code">{{ language(code) }}</option>
          }
        </datalist>

        <fieldset class="flex flex-col gap-3">
          <legend class="group-label mb-2">Sound and subtitles</legend>
          <label class="field w-64">
            <span class="field-label">Preferred audio language</span>
            <input
              class="input"
              name="preferredAudioLanguage"
              list="languages"
              placeholder="As the video has it"
              [value]="current.preferredAudioLanguage"
            />
          </label>
          <label class="field w-64">
            <span class="field-label">Preferred subtitle language</span>
            <input
              class="input"
              name="preferredSubtitleLanguage"
              list="languages"
              placeholder="None"
              [value]="current.preferredSubtitleLanguage"
            />
          </label>
          <label class="flex items-center gap-2 text-xs">
            <input
              type="checkbox"
              class="accent-accent"
              name="subtitlesEnabledByDefault"
              [checked]="current.subtitlesEnabledByDefault"
            />
            Show subtitles without being asked
          </label>
          <label class="flex items-center gap-2 text-xs">
            <input
              type="checkbox"
              class="accent-accent"
              name="preferHearingImpairedSubtitles"
              [checked]="current.preferHearingImpairedSubtitles"
            />
            Prefer subtitles for the deaf and hard of hearing
          </label>
          <label class="flex items-center gap-2 text-xs">
            <input
              type="checkbox"
              class="accent-accent"
              name="preferForcedSubtitles"
              [checked]="current.preferForcedSubtitles"
            />
            Otherwise show forced subtitles, for what the sound does not say
          </label>
        </fieldset>

        <fieldset class="flex flex-col gap-3">
          <legend class="group-label mb-2">Playback</legend>
          <label class="field w-64">
            <span class="field-label">Highest streaming quality</span>
            <select class="input" name="maxStreamingBitrateBps">
              @for (option of bitrates(); track option.value) {
                <option [value]="option.value" [selected]="option.value === bitrate()">
                  {{ option.label }}
                </option>
              }
            </select>
          </label>
          <label class="flex items-center gap-2 text-xs">
            <input
              type="checkbox"
              class="accent-accent"
              name="autoPlayNextEpisode"
              [checked]="current.autoPlayNextEpisode"
            />
            Play the next episode by itself
          </label>
        </fieldset>

        <fieldset class="flex flex-col gap-3">
          <legend class="group-label mb-2">Watch history</legend>
          <label class="field w-64">
            <span class="field-label">Keep a place to resume from after (%)</span>
            <input
              class="input"
              name="resumeThresholdPercent"
              type="number"
              min="0"
              max="99"
              [value]="current.resumeThresholdPercent"
            />
            @if (problem('resumeThresholdPercent'); as p) {
              <span class="field-error">{{ p }}</span>
            }
          </label>
          <label class="field w-64">
            <span class="field-label">Count as watched from (%)</span>
            <input
              class="input"
              name="playedThresholdPercent"
              type="number"
              min="1"
              max="100"
              [value]="current.playedThresholdPercent"
            />
            @if (problem('playedThresholdPercent'); as p) {
              <span class="field-error">{{ p }}</span>
            }
          </label>
        </fieldset>

        <p class="field-hint">
          Fractal’s interface is in English only, so there is no interface language to choose yet.
        </p>
        <div>
          <button type="submit" class="btn btn-primary" [disabled]="busy()">Save</button>
        </div>
      </form>
    }
  `,
})
export class Preferences {
  private readonly api = inject(ApiClient);
  private readonly auth = inject(Auth);
  private readonly toasts = inject(Toasts);

  protected readonly languages = LANGUAGES;
  protected readonly language = languageName;
  protected readonly preferences = computed(() => this.auth.user()?.preferences);
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  private readonly failure = signal<ApiError | null>(null);

  protected readonly bitrate = computed(() =>
    Number(this.preferences()?.maxStreamingBitrateBps ?? 0),
  );
  protected readonly bitrates = computed(() => {
    const own = this.bitrate();
    const values = own && !BITRATES.includes(own) ? [own, ...BITRATES] : BITRATES;
    return [
      { value: 0, label: 'No limit' },
      ...values.map((value) => ({ value, label: formatBitrate(value) })),
    ];
  });

  protected problem(field: string): string | undefined {
    return this.failure()?.violation(field);
  }

  protected async save(event: Event): Promise<void> {
    event.preventDefault();
    const form = new FormData(event.target as HTMLFormElement);
    const text = (name: string) => ((form.get(name) as string | null) ?? '').trim();
    const me = this.auth.user()!;
    const preferences: Omit<UserPreferences, '$typeName' | '$unknown'> = {
      interfaceLanguage: me.preferences?.interfaceLanguage ?? '',
      preferredAudioLanguage: text('preferredAudioLanguage'),
      preferredSubtitleLanguage: text('preferredSubtitleLanguage'),
      subtitlesEnabledByDefault: form.has('subtitlesEnabledByDefault'),
      preferHearingImpairedSubtitles: form.has('preferHearingImpairedSubtitles'),
      preferForcedSubtitles: form.has('preferForcedSubtitles'),
      maxStreamingBitrateBps: BigInt(text('maxStreamingBitrateBps') || 0),
      resumeThresholdPercent: Number(text('resumeThresholdPercent')),
      playedThresholdPercent: Number(text('playedThresholdPercent')),
      autoPlayNextEpisode: form.has('autoPlayNextEpisode'),
    };
    this.error.set('');
    this.failure.set(null);
    this.busy.set(true);
    try {
      // Read for its etag, which anything about the account may have changed.
      const now = await this.api.get(UserSchema, '/v1/users/me');
      this.auth.update(
        await this.api.patch(UserSchema, '/v1/users/me', { preferences, etag: now.etag }, [
          'preferences',
        ]),
      );
      this.toasts.show('Saved.', 'success');
    } catch (error) {
      this.failure.set(error instanceof ApiError ? error : null);
      this.error.set(errorMessage(error));
    } finally {
      this.busy.set(false);
    }
  }
}
