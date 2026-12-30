import {
  Component,
  computed,
  DestroyRef,
  effect,
  inject,
  input,
  signal,
  untracked,
} from '@angular/core';
import { anyUnpack, EmptySchema } from '@bufbuild/protobuf/wkt';
import {
  type MediaSource,
  type SubtitleStream,
  SubtitleStream_ExtractionState as Extraction,
} from '@gen/fractal/v1/media_pb';
import { type Operation, OperationSchema } from '@gen/fractal/v1/operation_pb';
import {
  type AlignmentResult,
  AlignmentResultSchema,
  AlignSubtitlesRequestSchema,
  AlignSubtitlesResponseSchema,
  AutoAlignSubtitleTrackRequestSchema,
  ExtractEmbeddedSubtitlesRequestSchema,
  file_fractal_v1_subtitle,
  ListSubtitleTracksResponseSchema,
  type SubtitleTrack,
  SubtitleTrack_Format as Format,
  SubtitleTrack_Origin as Origin,
  SubtitleTrack_SyncState as SyncState,
  SubtitleTrackSchema,
} from '@gen/fractal/v1/subtitle_pb';
import { Permission } from '@gen/fractal/v1/user_pb';

import { ApiClient, url } from '../../../core/api/client';
import { register } from '../../../core/api/decode';
import { errorMessage } from '../../../core/api/errors';
import { finished } from '../../../core/api/operations';
import { Auth } from '../../../core/auth/auth';
import { Dialogs } from '../../../shared/dialog';
import { languageName, seconds } from '../../../shared/format';
import { Actions, type MenuAction } from '../../../shared/menu';
import { Toasts } from '../../../shared/toasts';
import { Toggle } from '../../../shared/toggle';
import { Loaded } from '../resource';
import {
  type DetailsRequest,
  SubtitleDetailsDialog,
  SubtitleGenerateDialog,
  SubtitleUploadDialog,
  type UploadRequest,
} from './subtitle-dialogs';
import { SubtitleTiming } from './subtitle-timing';
import { type ItemRef } from './target';
import { shift, timingOf } from './timing';

// What extraction and alignment pack into their operations.
register(file_fractal_v1_subtitle);

const REASONS: Record<string, string> = {
  IMAGE_BASED_FORMAT:
    'These subtitles are pictures, not text, so they cannot be taken out as a track.',
  UNSUPPORTED_CODEC: 'The server cannot read this subtitle format.',
  UNDECODABLE_STREAM: 'This stream is damaged and could not be read.',
};

const ORIGINS: Record<Origin, string> = {
  [Origin.ORIGIN_UNSPECIFIED]: '',
  [Origin.EMBEDDED]: 'From the video',
  [Origin.SIDECAR]: 'File beside the video',
  [Origin.UPLOADED]: 'Uploaded',
  [Origin.GENERATED]: 'From the transcript',
};

const percent = (n: number) => `${Math.round(n * 100)}%`;

/** An item's subtitle tracks, and what can be done to make them right. */
@Component({
  selector: 'app-subtitles-panel',
  imports: [Actions, SubtitleTiming, Toggle],
  templateUrl: './subtitles-panel.html',
})
export class SubtitlesPanel {
  private readonly api = inject(ApiClient);
  private readonly auth = inject(Auth);
  private readonly dialogs = inject(Dialogs);
  private readonly toasts = inject(Toasts);

  readonly item = input.required<ItemRef>();
  readonly source = input<MediaSource>();
  readonly playable = input(false);
  /** Whether there is a transcript, to align with and to make tracks from. */
  readonly transcribed = input(false);
  /** Changes when the item does: the tracks are then read again. */
  readonly version = input<unknown>();

  protected readonly edit = computed(() => this.auth.can(Permission.METADATA_EDIT));
  protected readonly tracks = new Loaded<SubtitleTrack[]>();
  /** The track whose timing is open. */
  protected readonly timing = signal('');
  /** Alignments offered and not yet taken, by track. */
  protected readonly proposals = signal(new Map<string, AlignmentResult>());
  /** What is being waited for. */
  protected readonly working = signal('');
  private gone = false;

  protected readonly streams = computed(() => this.source()?.subtitles ?? []);
  protected readonly extractable = computed(() =>
    this.streams().filter((s) => s.extractionState === Extraction.EXTRACTABLE),
  );
  protected readonly alignable = computed(() =>
    (this.tracks.value() ?? []).filter((t) => t.origin !== Origin.GENERATED),
  );

  /** The item itself may be a new object each time the page is read. */
  private readonly id = computed(() => this.item().id);

  constructor() {
    inject(DestroyRef).onDestroy(() => (this.gone = true));
    effect(() => {
      this.id();
      untracked(() => {
        this.tracks.clear();
        this.proposals.set(new Map());
        this.timing.set('');
      });
    });
    effect(() => {
      this.id();
      this.version();
      untracked(() => void this.load());
    });
  }

  protected load(): Promise<void> {
    const { path } = this.item();
    return this.tracks.load(async () => {
      const response = await this.api.get(ListSubtitleTracksResponseSchema, `${path}/subtitles`, {
        query: { pageSize: 200 },
      });
      return response.subtitles;
    });
  }

  protected language(code: string): string {
    return languageName(code);
  }

  protected facts(track: SubtitleTrack): string {
    return [
      languageName(track.languageCode),
      ORIGINS[track.origin],
      Format[track.format],
      `${track.cueCount} ${track.cueCount === 1 ? 'line' : 'lines'}`,
      track.isForced ? 'forced' : '',
      track.isHearingImpaired ? 'SDH' : '',
      track.isDefault ? 'default' : '',
    ]
      .filter(Boolean)
      .join(' · ');
  }

  protected sync(track: SubtitleTrack): string {
    const timing = timingOf(track.timing);
    const moved = [
      timing.offset ? shift(timing.offset) : '',
      timing.rate !== 1 ? `× ${Math.round(timing.rate * 100000) / 100000}` : '',
    ]
      .filter(Boolean)
      .join(', ');
    switch (track.syncState) {
      case SyncState.MANUAL:
        return `Timed by hand${moved ? ` (${moved})` : ''}`;
      case SyncState.AUTO_ALIGNED:
        return `Aligned automatically${moved ? ` (${moved})` : ''}`;
      case SyncState.ALIGNMENT_PENDING:
        return 'Aligning…';
      case SyncState.ALIGNMENT_FAILED:
        return `Alignment failed${track.lastAlignment?.error ? `: ${track.lastAlignment.error.message}` : ''}`;
      default:
        return '';
    }
  }

  protected adjusted(track: SubtitleTrack): boolean {
    return track.syncState !== SyncState.UNADJUSTED;
  }

  protected generated(track: SubtitleTrack): boolean {
    return track.origin === Origin.GENERATED;
  }

  protected proposalText(result: AlignmentResult): string {
    const rate = result.rateFactor && result.rateFactor !== 1 ? ` at × ${result.rateFactor}` : '';
    return (
      `Proposed: shift ${shift(seconds(result.offset))}${rate}, confidence ` +
      `${percent(result.confidence)} (${result.matchedCueCount} of ${result.totalCueCount} lines heard).`
    );
  }

  protected menu(track: SubtitleTrack): MenuAction[] {
    return [
      { id: 'details', label: 'Edit details' },
      { id: 'reset', label: 'Reset timing', disabled: !this.adjusted(track) },
      { id: 'download', label: 'Download original' },
      { id: 'delete', label: 'Delete', danger: true },
    ];
  }

  protected async choose(action: string, track: SubtitleTrack): Promise<void> {
    const path = `${this.item().path}${url`/subtitles/${track.id}`}`;
    switch (action) {
      case 'details': {
        const data: DetailsRequest = { item: this.item(), track };
        this.dialogs
          .open<SubtitleTrack, DetailsRequest>(SubtitleDetailsDialog, data)
          .closed.subscribe((saved) => saved && this.replace(saved));
        break;
      }
      case 'reset':
        await this.attempt(async () =>
          this.replace(
            await this.api.post(SubtitleTrackSchema, `${path}:resetTiming`, {
              schema: EmptySchema,
              value: {},
            }),
          ),
        );
        break;
      case 'download':
        await this.attempt(() => this.download(track, path));
        break;
      case 'delete': {
        const sure = await this.dialogs.confirm({
          title: 'Delete subtitles',
          message: `Delete “${track.displayLabel}”?`,
          confirm: 'Delete',
          danger: true,
        });
        if (sure) {
          await this.attempt(async () => {
            await this.api.delete(path, { query: { etag: track.etag } });
            await this.load();
          });
        }
        break;
      }
    }
  }

  protected async enable(track: SubtitleTrack, enabled: boolean): Promise<void> {
    await this.attempt(async () =>
      this.replace(
        await this.api.patch(
          SubtitleTrackSchema,
          `${this.item().path}${url`/subtitles/${track.id}`}`,
          { enabled, etag: track.etag },
          ['enabled'],
        ),
      ),
    );
  }

  protected replace(track: SubtitleTrack): void {
    this.tracks.value.update((list) => list?.map((t) => (t.id === track.id ? track : t)) ?? null);
  }

  protected upload(): void {
    this.dialogs
      .open<SubtitleTrack, UploadRequest>(SubtitleUploadDialog, {
        item: this.item(),
        canAlign: this.transcribed(),
      })
      .closed.subscribe((track) => {
        if (track) {
          this.toasts.show(`Added “${track.displayLabel}”.`, 'success');
          void this.load();
        }
      });
  }

  protected generate(): void {
    this.dialogs
      .open<SubtitleTrack, { item: ItemRef }>(SubtitleGenerateDialog, { item: this.item() })
      .closed.subscribe((track) => {
        if (track) {
          this.toasts.show(`Added “${track.displayLabel}”.`, 'success');
          void this.load();
        }
      });
  }

  protected async extract(streams: SubtitleStream[]): Promise<void> {
    await this.wait('Extracting subtitles…', async () => {
      const done = await this.finish(
        await this.api.post(OperationSchema, `${this.item().path}:extractEmbeddedSubtitles`, {
          schema: ExtractEmbeddedSubtitlesRequestSchema,
          value: { streamIndexes: streams.map((s) => s.streamIndex) },
        }),
      );
      if (done) {
        await this.load();
      }
    });
  }

  /** Works out where a track should be, without moving it. */
  protected async propose(track: SubtitleTrack): Promise<void> {
    await this.wait('Aligning…', async () => {
      const done = await this.align(track, false);
      if (done) {
        this.proposals.update((all) => new Map(all).set(track.id, done));
      }
    });
  }

  protected async proposeAll(): Promise<void> {
    await this.wait('Aligning…', async () => {
      const done = await this.finish(
        await this.api.post(OperationSchema, `${this.item().path}:alignSubtitles`, {
          schema: AlignSubtitlesRequestSchema,
          value: { apply: false },
        }),
      );
      const response =
        done?.result.case === 'response'
          ? anyUnpack(done.result.value, AlignSubtitlesResponseSchema)
          : undefined;
      if (response) {
        this.proposals.set(new Map(response.alignments.map((a) => [a.subtitleId, a.result!])));
      }
    });
  }

  /** Takes a proposal: the person has seen how sure of it the server is. */
  protected async accept(track: SubtitleTrack): Promise<void> {
    await this.wait('Aligning…', async () => {
      const result = await this.align(track, true);
      if (!result) {
        return;
      }
      this.dismiss(track);
      if (!result.applied) {
        this.toasts.show(`Not applied: ${result.notAppliedReason}`, 'error');
      }
      await this.load();
    });
  }

  protected dismiss(track: SubtitleTrack): void {
    this.proposals.update((all) => {
      const next = new Map(all);
      next.delete(track.id);
      return next;
    });
  }

  private async align(track: SubtitleTrack, apply: boolean): Promise<AlignmentResult | undefined> {
    const done = await this.finish(
      await this.api.post(
        OperationSchema,
        `${this.item().path}${url`/subtitles/${track.id}`}:autoAlign`,
        {
          schema: AutoAlignSubtitleTrackRequestSchema,
          value: { apply, minConfidence: apply ? 0 : undefined },
        },
      ),
    );
    return done?.result.case === 'response'
      ? anyUnpack(done.result.value, AlignmentResultSchema)
      : undefined;
  }

  /** The operation once done, or null if it failed or is no longer wanted. */
  private async finish(operation: Operation): Promise<Operation | null> {
    const done = await finished(this.api, operation, () => this.gone);
    if (done?.result.case === 'error') {
      this.toasts.show(done.result.value.message, 'error');
      return null;
    }
    return done;
  }

  private async wait(what: string, work: () => Promise<void>): Promise<void> {
    this.working.set(what);
    await this.attempt(work);
    this.working.set('');
  }

  private async attempt(work: () => Promise<void>): Promise<void> {
    try {
      await work();
    } catch (error) {
      this.toasts.show(errorMessage(error), 'error');
      await this.load();
    }
  }

  private async download(track: SubtitleTrack, path: string): Promise<void> {
    const response = await this.api.raw(`${path}/content`, { query: { format: 'ORIGINAL' } });
    const link = document.createElement('a');
    link.href = URL.createObjectURL(await response.blob());
    link.download = `${track.languageCode}-${track.id}.${Format[track.format].toLowerCase()}`;
    link.click();
    URL.revokeObjectURL(link.href);
  }

  protected reason(stream: SubtitleStream): string {
    return REASONS[stream.notExtractableReason] ?? 'This stream cannot be taken out as a track.';
  }

  protected state(stream: SubtitleStream): 'extractable' | 'extracted' | 'not' {
    return stream.extractionState === Extraction.EXTRACTABLE
      ? 'extractable'
      : stream.extractionState === Extraction.EXTRACTED
        ? 'extracted'
        : 'not';
  }
}
