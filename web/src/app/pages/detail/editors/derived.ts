import { Component, computed, inject, input, signal } from '@angular/core';
import { type MediaSource, type PlaybackInfo, PlaybackInfo_State } from '@gen/fractal/v1/media_pb';
import { Permission } from '@gen/fractal/v1/user_pb';

import { Auth } from '../../../core/auth/auth';
import { seconds } from '../../../shared/format';
import { MarkersPanel } from './markers-panel';
import { SubtitlesPanel } from './subtitles-panel';
import { type ItemRef } from './target';
import { TranscriptPanel } from './transcript-panel';

/**
 * The subtitles, transcript and markers of a movie or episode, for those who
 * may change or queue them.
 */
@Component({
  selector: 'app-derived-media',
  imports: [MarkersPanel, SubtitlesPanel, TranscriptPanel],
  host: { class: 'flex flex-col gap-6' },
  template: `
    @if (shown()) {
      <app-subtitles-panel
        [item]="item()"
        [source]="source()"
        [playable]="playable()"
        [transcribed]="transcribed()"
        [version]="version()"
      />
      <app-transcript-panel
        [item]="item()"
        [version]="version()"
        (transcribed)="transcribed.set($event)"
      />
      <app-markers-panel
        [item]="item()"
        [length]="length()"
        [playable]="playable()"
        [version]="version()"
      />
    }
  `,
})
export class DerivedMedia {
  private readonly auth = inject(Auth);

  readonly item = input.required<ItemRef>();
  readonly source = input<MediaSource>();
  readonly playback = input<PlaybackInfo>();
  /** What the page read: when it reads again, so do the panels. */
  readonly version = input<unknown>();

  protected readonly transcribed = signal(false);
  protected readonly shown = computed(
    () => this.auth.can(Permission.METADATA_EDIT) || this.auth.can(Permission.TRANSCODE_MANAGE),
  );
  protected readonly length = computed(() => seconds(this.source()?.duration));
  protected readonly playable = computed(() => {
    const state = this.playback()?.state;
    return (
      state === PlaybackInfo_State.READY ||
      state === PlaybackInfo_State.PARTIAL ||
      state === PlaybackInfo_State.STALE ||
      !!this.playback()?.videoRenditions.length
    );
  });
}
