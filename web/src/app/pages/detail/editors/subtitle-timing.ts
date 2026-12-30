import {
  Component,
  computed,
  effect,
  inject,
  input,
  output,
  signal,
  untracked,
} from '@angular/core';
import { type SubtitleTrack, SubtitleTrackSchema } from '@gen/fractal/v1/subtitle_pb';

import { ApiClient, url } from '../../../core/api/client';
import { ApiError, errorMessage } from '../../../core/api/errors';
import { Player } from '../../../player/player';
import { type ItemRef } from './target';
import {
  type Cue,
  parseTimecode,
  parseVtt,
  shift,
  shown,
  timecode,
  timingOf,
  toDuration,
} from './timing';

/** Factors that undo a subtitle made for another frame rate. */
const RATES = [
  { value: 1, label: 'None' },
  { value: 1.042709, label: 'Made for 25 fps, video is 23.976' },
  { value: 0.959041, label: 'Made for 23.976 fps, video is 25' },
  { value: 1.001, label: 'Made for 24 fps, video is 23.976' },
  { value: 0.999001, label: 'Made for 23.976 fps, video is 24' },
];

const LINES = 4;

/**
 * Sets a track's offset and speed by hand, showing where its lines would fall
 * before saving, and plays the result.
 */
@Component({
  selector: 'app-subtitle-timing',
  templateUrl: './subtitle-timing.html',
})
export class SubtitleTiming {
  private readonly api = inject(ApiClient);
  private readonly player = inject(Player);

  readonly item = input.required<ItemRef>();
  readonly track = input.required<SubtitleTrack>();
  /** Whether there is a copy to play. */
  readonly playable = input(false);
  readonly saved = output<SubtitleTrack>();
  /** The track was changed elsewhere and is to be read again. */
  readonly stale = output<void>();
  readonly closed = output<void>();

  protected readonly offset = signal('0');
  protected readonly rate = signal(1);
  protected readonly lookAt = signal('');
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  /** The cues as the file has them; null until read. */
  private readonly cues = signal<Cue[] | null>(null);
  protected readonly cuesError = signal('');
  protected readonly loading = computed(() => this.cues() === null && !this.cuesError());

  protected readonly rates = computed(() => {
    const own = this.rate();
    return RATES.some((r) => r.value === own)
      ? RATES
      : [...RATES, { value: own, label: `× ${own}` }];
  });

  /** The timing being tried, or null while what is typed is no number. */
  protected readonly draft = computed(() => {
    const offset = Number(this.offset().trim().replace('−', '-') || '0');
    return Number.isFinite(offset)
      ? { offset, rate: this.rate(), anchor: timingOf(this.track().timing).anchor }
      : null;
  });

  private readonly dirty = computed(() => {
    const draft = this.draft();
    const now = timingOf(this.track().timing);
    return !!draft && (draft.offset !== now.offset || draft.rate !== now.rate);
  });

  /** The lines from the point looked at on, with where they would be shown. */
  protected readonly lines = computed(() => {
    const draft = this.draft() ?? timingOf(this.track().timing);
    const all = (this.cues() ?? []).map((cue) => ({
      file: timecode(cue.start),
      at: shown(cue.start, draft),
      until: shown(cue.end, draft),
      text: cue.text,
    }));
    const from = parseTimecode(this.lookAt()) ?? 0;
    const next = all.findIndex((line) => line.until >= from);
    const start = next < 0 ? Math.max(0, all.length - LINES) : next;
    return all.slice(start, start + LINES);
  });

  protected readonly timecode = timecode;
  protected readonly describe = shift;

  constructor() {
    // The fields follow the track when it is another, or has been saved.
    const saved = computed(() => timingOf(this.track().timing), {
      equal: (a, b) => a.offset === b.offset && a.rate === b.rate,
    });
    effect(() => {
      const timing = saved();
      untracked(() => {
        this.offset.set(String(timing.offset));
        this.rate.set(timing.rate);
      });
    });
    const id = computed(() => this.track().id);
    effect(() => {
      const track = id();
      untracked(() => void this.readCues(track));
    });
  }

  protected nudge(by: number): void {
    const from = this.draft()?.offset ?? 0;
    this.offset.set(String(Math.round((from + by) * 1000) / 1000));
  }

  protected async save(): Promise<boolean> {
    const draft = this.draft();
    if (!draft) {
      this.error.set('The offset is a number of seconds, such as -2.5.');
      return false;
    }
    if (!this.dirty()) {
      return true;
    }
    this.busy.set(true);
    this.error.set('');
    try {
      const track = await this.api.patch(
        SubtitleTrackSchema,
        `${this.item().path}${url`/subtitles/${this.track().id}`}`,
        {
          etag: this.track().etag,
          timing: {
            offset: toDuration(draft.offset),
            rateFactor: draft.rate,
            anchorTime: toDuration(draft.anchor),
          },
        },
        ['timing'],
      );
      this.saved.emit(track);
      return true;
    } catch (error) {
      if (error instanceof ApiError && error.status === 'ABORTED') {
        this.error.set('This track was changed elsewhere. Its new timing is shown; try again.');
        this.stale.emit();
      } else {
        this.error.set(errorMessage(error));
      }
      return false;
    } finally {
      this.busy.set(false);
    }
  }

  /** Saves, then plays from just before the first of the lines shown. */
  protected async tryIt(): Promise<void> {
    const at = (this.lines()[0]?.at ?? 0) - 3;
    const { kind, id } = this.item();
    const track = this.track().id;
    if (await this.save()) {
      await this.player.tryOut({ kind, id }, at, track);
    }
  }

  private async readCues(id: string): Promise<void> {
    this.cues.set(null);
    this.cuesError.set('');
    try {
      const response = await this.api.raw(`${this.item().path}${url`/subtitles/${id}/content`}`, {
        query: { format: 'WEBVTT', applyTiming: false },
      });
      const cues = parseVtt(await response.text());
      if (this.track().id !== id) {
        return;
      }
      this.cues.set(cues);
      if (cues.length && !this.lookAt()) {
        this.lookAt.set(timecode(Math.floor(shown(cues[0].start, timingOf(this.track().timing)))));
      }
    } catch (error) {
      this.cuesError.set(errorMessage(error));
    }
  }
}
