import { Component, computed, inject, input } from '@angular/core';
import { type MediaSource, type PlaybackInfo } from '@gen/fractal/v1/media_pb';
import { type WatchState } from '@gen/fractal/v1/watch_state_pb';

import { playability } from '../pages/detail/playability';
import { formatTimecode, seconds } from '../shared/format';
import { Icon } from '../shared/icon';
import { Player, type Target } from './player';

/** Play, or resume and start over, for a title that can be played. */
@Component({
  selector: 'app-play-buttons',
  imports: [Icon],
  host: { class: 'contents' },
  template: `
    @if (playable()) {
      <button type="button" class="btn btn-primary" (click)="play(false)">
        <app-icon name="play" [size]="13" />
        {{ resumeAt() ? 'Resume from ' + time(resumeAt()) : 'Play' }}
      </button>
      @if (resumeAt()) {
        <button type="button" class="btn" (click)="play(true)">Start over</button>
      }
    }
  `,
})
export class PlayButtons {
  private readonly player = inject(Player);

  readonly target = input.required<Target>();
  readonly source = input<MediaSource>();
  readonly playback = input<PlaybackInfo>();
  readonly state = input<WatchState>();

  protected readonly time = formatTimecode;
  protected readonly playable = computed(
    () => playability(this.source(), this.playback()).playable,
  );
  protected readonly resumeAt = computed(() => Math.floor(seconds(this.state()?.position)));

  protected play(fromStart: boolean): void {
    void this.player.play(this.target(), { fromStart });
  }
}
