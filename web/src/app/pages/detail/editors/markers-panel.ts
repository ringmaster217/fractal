import { Component, computed, effect, inject, input, signal, untracked } from '@angular/core';
import {
  DetectMarkersRequestSchema,
  ListMarkersResponseSchema,
  type Marker,
  Marker_Source as Source,
  Marker_Type as Type,
  MarkerSchema,
} from '@gen/fractal/v1/marker_pb';
import { TranscodeJobSchema } from '@gen/fractal/v1/transcode_job_pb';
import { Permission } from '@gen/fractal/v1/user_pb';

import { ApiClient, url } from '../../../core/api/client';
import { ApiError, errorMessage } from '../../../core/api/errors';
import { Auth } from '../../../core/auth/auth';
import { Player } from '../../../player/player';
import { Dialogs } from '../../../shared/dialog';
import { seconds } from '../../../shared/format';
import { Toasts } from '../../../shared/toasts';
import { Toggle } from '../../../shared/toggle';
import { follow, Loaded } from '../resource';
import { type ItemRef } from './target';
import { parseTimecode, timecode, toDuration } from './timing';

const TYPES = [Type.INTRO, Type.RECAP, Type.CREDITS, Type.PREVIEW, Type.COMMERCIAL];

const TYPE_NAMES: Record<Type, string> = {
  [Type.TYPE_UNSPECIFIED]: 'Other',
  [Type.INTRO]: 'Intro',
  [Type.RECAP]: 'Recap',
  [Type.CREDITS]: 'Credits',
  [Type.PREVIEW]: 'Preview',
  [Type.COMMERCIAL]: 'Commercial',
};

const COLORS: Record<Type, string> = {
  [Type.TYPE_UNSPECIFIED]: 'bg-muted',
  [Type.INTRO]: 'bg-accent',
  [Type.RECAP]: 'bg-accent-fg',
  [Type.CREDITS]: 'bg-success',
  [Type.PREVIEW]: 'bg-warn',
  [Type.COMMERCIAL]: 'bg-danger',
};

/** The marker being added or changed; times are as typed. */
interface Draft {
  /** Null for a new one. */
  marker: Marker | null;
  type: Type;
  start: string;
  end: string;
  /** Empty to land at the end. */
  skipTo: string;
}

/** An item's markers on its timeline, edited by hand or looked for. */
@Component({
  selector: 'app-markers-panel',
  imports: [Toggle],
  templateUrl: './markers-panel.html',
})
export class MarkersPanel {
  private readonly api = inject(ApiClient);
  private readonly auth = inject(Auth);
  private readonly dialogs = inject(Dialogs);
  private readonly toasts = inject(Toasts);
  private readonly player = inject(Player);

  readonly item = input.required<ItemRef>();
  /** Of the video, in seconds. */
  readonly length = input(0);
  readonly playable = input(false);
  /** Changes when the item does: the markers are then read again. */
  readonly version = input<unknown>();

  protected readonly edit = computed(() => this.auth.can(Permission.METADATA_EDIT));
  protected readonly detect = computed(() => this.auth.can(Permission.TRANSCODE_MANAGE));
  protected readonly data = new Loaded<Marker[]>();
  protected readonly draft = signal<Draft | null>(null);
  protected readonly busy = signal(false);
  protected readonly error = signal('');

  protected readonly types = TYPES;
  protected readonly typeNames = TYPE_NAMES;
  protected readonly timecode = timecode;

  /** Where the marker being edited begins and ends, as far as it can be read. */
  protected readonly times = computed(() => {
    const draft = this.draft();
    return {
      start: (draft && parseTimecode(draft.start)) ?? 0,
      end: (draft && parseTimecode(draft.end)) ?? 0,
    };
  });

  /** Where the player is, if it has this title. */
  protected readonly at = computed(() => {
    const target = this.player.target();
    return target?.id === this.item().id ? this.player.position() : null;
  });

  protected readonly bars = computed(() => {
    const length = this.length() || 1;
    const part = (n: number) => Math.min(100, Math.max(0, (n / length) * 100));
    return (this.data.value() ?? []).map((marker) => {
      const left = part(seconds(marker.startTime));
      return {
        marker,
        left,
        width: Math.max(0.5, part(seconds(marker.endTime)) - left),
        color: COLORS[marker.type],
        label: this.describe(marker),
      };
    });
  });

  /** The item itself may be a new object each time the page is read. */
  private readonly id = computed(() => this.item().id);

  constructor() {
    effect(() => {
      this.id();
      untracked(() => {
        this.data.clear();
        this.draft.set(null);
      });
    });
    effect(() => {
      this.id();
      this.version();
      untracked(() => void this.load());
    });
    // Detection is told of by the jobs, to those who may see them.
    follow(
      () => (this.detect() ? ['transcodeJobs'] : []),
      () => void this.load(),
    );
  }

  private load(): Promise<void> {
    const { path } = this.item();
    return this.data.load(async () => {
      const response = await this.api.get(ListMarkersResponseSchema, `${path}/markers`, {
        query: { pageSize: 200 },
      });
      return response.markers;
    });
  }

  protected describe(marker: Marker): string {
    return `${TYPE_NAMES[marker.type]} ${timecode(seconds(marker.startTime))} to ${timecode(seconds(marker.endTime))}`;
  }

  protected origin(marker: Marker): string {
    switch (marker.source) {
      case Source.DETECTED:
        return `Detected, ${Math.round(marker.confidence * 100)}% sure`;
      case Source.CHAPTER_DERIVED:
        return 'From a chapter';
      case Source.PROVIDER:
        return 'From a provider';
      default:
        return 'Set by hand';
    }
  }

  protected add(): void {
    const start = Math.floor(this.at() ?? 0);
    this.error.set('');
    this.draft.set({
      marker: null,
      type: Type.INTRO,
      start: timecode(start),
      end: timecode(Math.min(this.length() || start + 30, start + 30)),
      skipTo: '',
    });
  }

  protected open(marker: Marker): void {
    const skip = marker.skipToTime && seconds(marker.skipToTime);
    this.error.set('');
    this.draft.set({
      marker,
      type: marker.type,
      start: timecode(seconds(marker.startTime)),
      end: timecode(seconds(marker.endTime)),
      skipTo: skip !== undefined && skip !== seconds(marker.endTime) ? timecode(skip) : '',
    });
  }

  protected change(part: Partial<Draft>): void {
    this.draft.update((draft) => draft && { ...draft, ...part });
  }

  /** Saves what is being edited; false if it cannot be. */
  protected async save(): Promise<boolean> {
    const draft = this.draft();
    if (!draft) {
      return false;
    }
    const start = parseTimecode(draft.start);
    const end = parseTimecode(draft.end);
    const skip = draft.skipTo.trim() ? parseTimecode(draft.skipTo) : undefined;
    if (start === null || end === null || skip === null) {
      this.error.set('Times are written like 1:02:03.5, 2:03 or 90.');
      return false;
    }
    const value = {
      type: draft.type,
      startTime: toDuration(start),
      endTime: toDuration(end),
      skipToTime: skip === undefined ? undefined : toDuration(skip),
    };
    this.busy.set(true);
    this.error.set('');
    try {
      const { path } = this.item();
      const marker = draft.marker;
      const saved = marker
        ? await this.api.patch(
            MarkerSchema,
            `${path}${url`/markers/${marker.id}`}`,
            { ...value, etag: marker.etag },
            ['type', 'startTime', 'endTime', 'skipToTime'],
          )
        : await this.api.post(MarkerSchema, `${path}/markers`, { schema: MarkerSchema, value });
      await this.load();
      if (this.draft() === draft) {
        this.open(saved);
      }
      return true;
    } catch (error) {
      if (error instanceof ApiError && error.status === 'ABORTED') {
        await this.load();
        const now = this.data.value()?.find((m) => m.id === draft.marker?.id);
        if (now) {
          this.open(now);
        }
        this.error.set('This marker was changed elsewhere and is shown as it is now.');
      } else {
        this.error.set(errorMessage(error));
      }
      return false;
    } finally {
      this.busy.set(false);
    }
  }

  /** Saves, then plays from shortly before the marker, to see the skip offered. */
  protected async tryIt(): Promise<void> {
    const at = this.times().start - 5;
    const { kind, id } = this.item();
    if (await this.save()) {
      await this.player.tryOut({ kind, id }, at);
    }
  }

  protected async enable(marker: Marker, enabled: boolean): Promise<void> {
    await this.attempt(async () => {
      await this.api.patch(
        MarkerSchema,
        `${this.item().path}${url`/markers/${marker.id}`}`,
        { enabled, etag: marker.etag },
        ['enabled'],
      );
    });
  }

  protected async delete(marker: Marker): Promise<void> {
    const sure = await this.dialogs.confirm({
      title: 'Delete marker',
      message: `Delete the marker “${this.describe(marker)}”?`,
      confirm: 'Delete',
      danger: true,
    });
    if (!sure) {
      return;
    }
    if (this.draft()?.marker?.id === marker.id) {
      this.draft.set(null);
    }
    await this.attempt(() =>
      this.api.delete(`${this.item().path}${url`/markers/${marker.id}`}`, {
        query: { etag: marker.etag },
      }),
    );
  }

  protected async look(): Promise<void> {
    try {
      await this.api.post(TranscodeJobSchema, `${this.item().path}:detectMarkers`, {
        schema: DetectMarkersRequestSchema,
        value: {},
      });
      this.toasts.show(
        this.item().kind === 'episode'
          ? 'Queued. An intro is found once another episode of the season has been looked at too.'
          : 'Queued. Markers appear here when it has been done.',
        'success',
      );
    } catch (error) {
      this.toasts.show(errorMessage(error), 'error');
    }
  }

  private async attempt(work: () => Promise<void>): Promise<void> {
    try {
      await work();
    } catch (error) {
      this.toasts.show(errorMessage(error), 'error');
    }
    await this.load();
  }
}
