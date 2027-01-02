import { Component, computed, inject, input, signal } from '@angular/core';
import { Router, RouterLink } from '@angular/router';
import { clone } from '@bufbuild/protobuf';
import { type Duration, timestampDate } from '@bufbuild/protobuf/wkt';
import {
  type Settings,
  SettingsSchema,
  TranscriptionSettings_WhisperModel as WhisperModel,
} from '@gen/fractal/v1/settings_pb';
import {
  ListStorageLocationsResponseSchema,
  type StorageLocation,
} from '@gen/fractal/v1/storage_location_pb';
import {
  type TranscodeCapabilities,
  TranscodeCapabilities_Availability as Availability,
  TranscodeCapabilitiesSchema,
} from '@gen/fractal/v1/capabilities_pb';
import {
  ListTranscodeProfilesResponseSchema,
  type TranscodeProfile,
  TranscodeProfile_Kind as ProfileKind,
} from '@gen/fractal/v1/transcode_profile_pb';
import { Permission } from '@gen/fractal/v1/user_pb';

import { ApiClient } from '../../core/api/client';
import { ApiError, errorMessage } from '../../core/api/errors';
import { Auth } from '../../core/auth/auth';
import { Dialogs } from '../../shared/dialog';
import {
  bytesInput,
  durationInput,
  parseBytes,
  parseDuration,
  relativeTime,
  seconds,
} from '../../shared/format';
import { Tabs } from '../../shared/tabs';
import { Toasts } from '../../shared/toasts';
import { Toggle } from '../../shared/toggle';
import { Loaded } from '../detail/resource';
import { type Field, type Kind, modelName, TABS } from './settings-fields';
import { SoftwareUpdateCard } from './software-update';

type Values = Record<string, unknown>;

export function read(settings: Settings, path: string): unknown {
  return path
    .split('.')
    .reduce<unknown>((at, name) => (at as Values | undefined)?.[name], settings);
}

function write(settings: Settings, path: string, value: unknown): void {
  const names = path.split('.');
  const last = names.pop()!;
  const at = names.reduce((at, name) => (at[name] ??= {}) as Values, settings as unknown as Values);
  at[last] = value;
}

/** Whether two values of a field say the same. The order of ticked boxes does not. */
function same(kind: Kind, a: unknown, b: unknown): boolean {
  const unordered = kind === 'enums' || kind === 'videoProfiles' || kind === 'audioProfiles';
  const text = (v: unknown) =>
    JSON.stringify(unordered ? [...((v as unknown[]) ?? [])].sort() : v, (_, x: unknown) =>
      typeof x === 'bigint' ? String(x) : x,
    );
  return text(a) === text(b);
}

/** A value as its input shows it. */
function shown(kind: Kind, value: unknown): string {
  switch (kind) {
    case 'duration':
      return value ? durationInput(seconds(value as Duration)) : '0s';
    case 'bytes':
      return bytesInput((value as bigint | undefined) ?? 0n);
    case 'strings':
      return ((value as string[] | undefined) ?? []).join('\n');
    case 'numbers':
      return ((value as number[] | undefined) ?? []).join(', ');
    default:
      return String(value ?? '');
  }
}

/** What an input's text means, or undefined if nothing. */
function parsed(kind: Kind, text: string): unknown {
  switch (kind) {
    case 'int': {
      const n = Number(text);
      return text.trim() && Number.isInteger(n) && Math.abs(n) < 2 ** 31 ? n : undefined;
    }
    case 'float': {
      const n = Number(text);
      return text.trim() && Number.isFinite(n) ? n : undefined;
    }
    case 'duration': {
      const total = parseDuration(text);
      if (total === null) {
        return undefined;
      }
      const whole = Math.floor(total);
      return {
        $typeName: 'google.protobuf.Duration',
        seconds: BigInt(whole),
        nanos: Math.round((total - whole) * 1e9),
      };
    }
    case 'bytes': {
      const bytes = parseBytes(text);
      return bytes === null ? undefined : BigInt(bytes);
    }
    case 'strings':
      return text
        .split('\n')
        .map((line) => line.trim())
        .filter((line) => line);
    case 'numbers': {
      const parts = text.split(/[,\s]+/).filter((part) => part);
      const numbers = parts.map(Number);
      return numbers.every((n) => Number.isInteger(n) && Math.abs(n) < 2 ** 31)
        ? numbers
        : undefined;
    }
    default:
      return text;
  }
}

const PROBLEMS: Partial<Record<Kind, string>> = {
  int: 'Write a whole number.',
  float: 'Write a number.',
  duration: 'Write a time such as 30s, 5m or 1h30m.',
  bytes: 'Write a size such as 10 GB.',
  numbers: 'Write whole numbers separated by commas.',
};

const FIELDS = new Map(
  TABS.flatMap((tab) => tab.sections.flatMap((s) => s.fields)).map((f) => [f.path, f]),
);

/**
 * The server's settings. A save sends only the fields changed on its tab, so it
 * never undoes what another administrator changed elsewhere.
 */
@Component({
  selector: 'app-settings',
  imports: [RouterLink, SoftwareUpdateCard, Tabs, Toggle],
  templateUrl: './settings.html',
  host: { '(window:beforeunload)': 'unloading($event)' },
})
export class SettingsPage {
  private readonly api = inject(ApiClient);
  private readonly dialogs = inject(Dialogs);
  private readonly toasts = inject(Toasts);
  private readonly router = inject(Router);
  protected readonly mayTranscode = inject(Auth).can(Permission.TRANSCODE_MANAGE);

  /** From the query. */
  readonly tab = input<string>();

  protected readonly selected = computed(() => TABS.find((t) => t.id === this.tab()) ?? TABS[0]);
  /** The settings as the server last said them. */
  protected readonly data = new Loaded<Settings>();
  /** The settings with what has been edited. */
  protected readonly draft = signal<Settings | null>(null);
  /** What is typed in the inputs that were edited. */
  private readonly texts = signal(new Map<string, string>());
  protected readonly removeKey = signal(false);
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly stale = signal(false);
  private readonly failure = signal<ApiError | null>(null);

  private readonly profiles = signal<TranscodeProfile[]>([]);
  protected readonly locations = signal<StorageLocation[]>([]);
  private readonly capabilities = signal<TranscodeCapabilities | null>(null);

  /** The fields edited and not saved, on every tab. */
  private readonly pending = computed(() => {
    const [saved, draft] = [this.data.value(), this.draft()];
    if (!saved || !draft) {
      return [];
    }
    return [...FIELDS.values()].filter((field) =>
      field.kind === 'secret'
        ? this.removeKey() || draft.tmdbApiKey !== ''
        : this.invalid(field) ||
          !same(field.kind, read(saved, field.path), read(draft, field.path)),
    );
  });

  protected readonly tabs = computed(() =>
    TABS.map((tab) => ({
      id: tab.id,
      label: this.pendingOf(tab.id).length ? `${tab.label} •` : tab.label,
    })),
  );

  protected readonly changes = computed(() => this.pendingOf(this.selected().id));
  protected readonly blocked = computed(() => this.changes().some((f) => this.invalid(f)));

  protected readonly updated = computed(() => {
    const at = this.data.value()?.updateTime;
    return at ? relativeTime(timestampDate(at)) : '';
  });

  constructor() {
    void this.load();
    void this.loadChoices();
  }

  protected async load(): Promise<void> {
    await this.data.load(() => this.api.get(SettingsSchema, '/v1/settings'));
    const saved = this.data.value();
    if (saved) {
      this.draft.set(clone(SettingsSchema, saved));
    }
  }

  /** What the pickers offer. */
  private async loadChoices(): Promise<void> {
    const attempt = async (load: () => Promise<void>) => {
      try {
        await load();
      } catch (error) {
        this.toasts.show(errorMessage(error), 'error');
      }
    };
    await Promise.all([
      attempt(async () =>
        this.profiles.set(
          (
            await this.api.get(ListTranscodeProfilesResponseSchema, '/v1/transcodeProfiles', {
              query: { pageSize: 200 },
            })
          ).transcodeProfiles,
        ),
      ),
      attempt(async () =>
        this.locations.set(
          (
            await this.api.get(ListStorageLocationsResponseSchema, '/v1/storageLocations', {
              query: { pageSize: 200, orderBy: 'displayName' },
            })
          ).storageLocations,
        ),
      ),
      attempt(async () =>
        this.capabilities.set(
          await this.api.get(TranscodeCapabilitiesSchema, '/v1/transcodeCapabilities'),
        ),
      ),
    ]);
  }

  private pendingOf(tab: string): Field[] {
    const paths = new Set(
      TABS.find((t) => t.id === tab)!.sections.flatMap((s) => s.fields.map((f) => f.path)),
    );
    return this.pending().filter((f) => paths.has(f.path));
  }

  protected choose(tab: string): void {
    this.error.set('');
    this.failure.set(null);
    void this.router.navigate(['/admin/settings'], { queryParams: { tab } });
  }

  protected value(field: Field): unknown {
    return read(this.draft()!, field.path);
  }

  protected text(field: Field): string {
    return this.texts().get(field.path) ?? shown(field.kind, this.value(field));
  }

  protected list(field: Field): unknown[] {
    return (this.value(field) as unknown[] | undefined) ?? [];
  }

  private invalid(field: Field): boolean {
    const text = this.texts().get(field.path);
    return text !== undefined && parsed(field.kind, text) === undefined;
  }

  protected problem(field: Field): string {
    if (this.invalid(field)) {
      return PROBLEMS[field.kind] ?? '';
    }
    return this.failure()?.violation(field.path) ?? '';
  }

  protected set(field: Field, value: unknown): void {
    const next = clone(SettingsSchema, this.draft()!);
    write(next, field.path, value);
    this.draft.set(next);
  }

  protected typed(field: Field, text: string): void {
    this.texts.update((texts) => new Map(texts).set(field.path, text));
    const value = parsed(field.kind, text);
    if (value !== undefined) {
      this.set(field, value);
    }
  }

  protected tick(field: Field, item: unknown, ticked: boolean): void {
    const others = this.list(field).filter((x) => x !== item);
    this.set(field, ticked ? [...others, item] : others);
  }

  protected profilesOf(kind: Kind): { id: string; label: string }[] {
    const wanted = kind === 'videoProfiles' ? ProfileKind.VIDEO : ProfileKind.AUDIO;
    return this.profiles()
      .filter((p) => p.kind === wanted)
      .map((p) => ({ id: p.id, label: p.displayName + (p.enabled ? '' : ' (disabled)') }));
  }

  /** What the workers can do with a choice: a setting may rest on one that is away. */
  protected note(field: Field, value: number): string {
    const capabilities = this.capabilities();
    if (!capabilities) {
      return '';
    }
    let found: { availability: Availability; lastSeenTime?: unknown }[];
    // Those that would be fetched by the worker that needs them.
    let fetched: { name: string; availability: Availability }[] = [];
    if (field.path === 'transcoding.hardwareAcceleration.allowedBackends') {
      found = capabilities.accelerators.filter((a) => a.backend === value);
    } else if (field.path === 'transcription.model' && value !== WhisperModel.CUSTOM) {
      found = capabilities.whisperModels.filter((m) => m.name === modelName(value));
      fetched = capabilities.downloadableWhisperModels.filter((m) => m.name === modelName(value));
    } else {
      return '';
    }
    if (found.some((c) => c.availability === Availability.ONLINE)) {
      return '';
    }
    if (fetched.some((c) => c.availability === Availability.ONLINE)) {
      return ' — downloaded when first used';
    }
    return found.length ? ' — its workers are away' : ' — no worker has it';
  }

  protected discard(): void {
    const paths = new Set(this.changes().map((f) => f.path));
    this.rebase(
      this.data.value()!,
      this.pending().filter((f) => !paths.has(f.path)),
    );
    if (paths.has('tmdbApiKey')) {
      this.removeKey.set(false);
    }
    this.error.set('');
    this.failure.set(null);
  }

  /** Puts the edits that are kept on top of the settings as they now are. */
  private rebase(fresh: Settings, keep: Field[]): void {
    const draft = this.draft()!;
    const next = clone(SettingsSchema, fresh);
    for (const field of keep) {
      write(next, field.path, read(draft, field.path));
    }
    this.texts.update(
      (texts) => new Map([...texts].filter(([path]) => keep.some((f) => f.path === path))),
    );
    this.draft.set(next);
    this.data.value.set(fresh);
  }

  protected async save(event: Event): Promise<void> {
    event.preventDefault();
    const fields = this.changes();
    if (!fields.length || this.blocked()) {
      return;
    }
    const value = clone(SettingsSchema, this.draft()!);
    value.etag = this.data.value()!.etag;
    this.error.set('');
    this.failure.set(null);
    this.stale.set(false);
    this.busy.set(true);
    try {
      const saved = await this.api.patch(
        SettingsSchema,
        '/v1/settings',
        value,
        fields.map((f) => f.path),
      );
      this.rebase(
        saved,
        this.pending().filter((f) => !fields.includes(f)),
      );
      if (fields.some((f) => f.kind === 'secret')) {
        this.removeKey.set(false);
      }
      this.toasts.show('Saved.', 'success');
    } catch (error) {
      this.failure.set(error instanceof ApiError ? error : null);
      if (error instanceof ApiError && error.status === 'ABORTED') {
        this.stale.set(true);
      } else {
        this.error.set(errorMessage(error));
      }
    } finally {
      this.busy.set(false);
    }
  }

  /** Reads what another administrator saved, keeping the edits made here. */
  protected async reload(): Promise<void> {
    try {
      const fresh = await this.api.get(SettingsSchema, '/v1/settings');
      this.rebase(fresh, this.pending());
      this.stale.set(false);
    } catch (error) {
      this.toasts.show(errorMessage(error), 'error');
    }
  }

  /** Asked by the router before the page is left. */
  mayLeave(): boolean | Promise<boolean> {
    if (!this.pending().length) {
      return true;
    }
    return this.dialogs.confirm({
      title: 'Leave without saving?',
      message: 'The settings you changed have not been saved.',
      confirm: 'Leave',
      danger: true,
    });
  }

  protected unloading(event: Event): void {
    if (this.pending().length) {
      event.preventDefault();
    }
  }
}
