import { CdkMenu, CdkMenuItemRadio, CdkMenuTrigger } from '@angular/cdk/menu';
import { NgTemplateOutlet } from '@angular/common';
import {
  afterNextRender,
  Component,
  computed,
  DestroyRef,
  effect,
  type ElementRef,
  inject,
  Injector,
  signal,
  untracked,
  viewChild,
} from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { NavigationStart, Router } from '@angular/router';

import { resolution } from '../pages/library/models';
import { formatTimecode, languageName } from '../shared/format';
import { Icon } from '../shared/icon';
import { type Track } from './engine';
import { skipLabel, thumbnailAt } from './extras';
import { Player } from './player';

const HIDE_AFTER_MS = 3000;
const SKIP_SECONDS = 10;
const VOLUME_STEP = 0.05;
/** Half the width of the seek bar's thumb, which its ends are short by. */
const THUMB_RADIUS = 6.5;

/** The player, filling the window or as a bar along its foot. */
@Component({
  selector: 'app-player',
  imports: [CdkMenu, CdkMenuItemRadio, CdkMenuTrigger, Icon, NgTemplateOutlet],
  templateUrl: './player-view.html',
  host: {
    '(document:keydown)': 'key($event)',
    '(document:fullscreenchange)': 'fullscreen.set(!!document.fullscreenElement)',
  },
})
export class PlayerView {
  protected readonly player = inject(Player);
  protected readonly document = document;
  private readonly injector = inject(Injector);

  private readonly stage = viewChild.required<ElementRef<HTMLElement>>('stage');
  private readonly playButton = viewChild<ElementRef<HTMLButtonElement>>('playButton');

  protected readonly time = formatTimecode;
  protected readonly canPip = document.pictureInPictureEnabled;
  protected readonly fullscreen = signal(!!document.fullscreenElement);
  /** Nothing has been touched for a while. */
  private readonly idle = signal(false);
  /** Where the seek bar is being dragged to. */
  protected readonly scrubbing = signal<number | null>(null);

  /** The moment the pointer is over on the seek bar. */
  private readonly hovering = signal<number | null>(null);
  /** What is at the moment being looked for. */
  protected readonly preview = computed(() => {
    const at = this.scrubbing() ?? this.hovering();
    const duration = this.player.duration();
    if (at === null || !duration) {
      return null;
    }
    const thumbnails = this.player.thumbnails();
    const picture = thumbnails && thumbnailAt(thumbnails, at);
    const chapter = [...this.player.chapters()].reverse().find((c) => c.start <= at)?.title;
    return { at, picture, chapter, left: this.along(at / duration) };
  });
  /** Where chapters begin, along the seek bar. */
  protected readonly marks = computed(() => {
    const duration = this.player.duration();
    return this.player
      .chapters()
      .filter((c) => c.start > 0 && c.start < duration)
      .map((c) => ({ start: c.start, left: this.along(c.start / duration) }));
  });
  protected readonly skipLabel = skipLabel;

  protected readonly at = computed(() => this.scrubbing() ?? this.player.position());
  protected readonly filled = computed(() => {
    const duration = this.player.duration();
    return duration ? (this.at() / duration) * 100 : 0;
  });
  protected readonly quality = computed(() => {
    const { width, height } = this.player.size();
    return resolution(width, height);
  });
  /** The controls leave the picture alone while it plays unattended. */
  protected readonly hidden = computed(() => this.idle() && this.player.playing());

  private timer?: ReturnType<typeof setTimeout>;

  constructor() {
    const destroy = inject(DestroyRef);
    // A shortcut only: the buttons do the same by keyboard.
    const clicked = () => this.stageClicked();
    this.player.video.addEventListener('click', clicked);
    afterNextRender(() => this.stage().nativeElement.append(this.player.video));
    destroy.onDestroy(() => {
      this.player.video.removeEventListener('click', clicked);
      clearTimeout(this.timer);
    });

    // Going to another page, by the back button say, leaves it playing below.
    inject(Router)
      .events.pipe(takeUntilDestroyed(destroy))
      .subscribe((event) => {
        if (event instanceof NavigationStart && this.player.full()) {
          this.minimize();
        }
      });

    effect(() => {
      if (this.player.full()) {
        untracked(() => {
          this.wake();
          afterNextRender(() => this.playButton()?.nativeElement.focus(), {
            injector: this.injector,
          });
        });
      }
    });
  }

  protected wake(): void {
    this.idle.set(false);
    clearTimeout(this.timer);
    this.timer = setTimeout(() => {
      // Not from under an open menu.
      if (
        !document.querySelector('.cdk-overlay-container [cdkmenu], .cdk-overlay-container .menu')
      ) {
        this.idle.set(true);
      }
    }, HIDE_AFTER_MS);
  }

  private stageClicked(): void {
    if (this.player.mini()) {
      this.player.mode.set('full');
    } else {
      this.player.toggle();
      this.wake();
    }
  }

  protected minimize(): void {
    if (this.player.problem()) {
      void this.player.close();
      return;
    }
    if (document.fullscreenElement) {
      void document.exitFullscreen().catch(() => undefined);
    }
    this.player.mode.set('mini');
  }

  protected hover(event: PointerEvent): void {
    const bar = (event.currentTarget as HTMLElement).getBoundingClientRect();
    const track = bar.width - 2 * THUMB_RADIUS;
    const fraction = track > 0 ? (event.clientX - bar.left - THUMB_RADIUS) / track : 0;
    this.hovering.set(Math.min(1, Math.max(0, fraction)) * this.player.duration());
  }

  protected unhover(): void {
    this.hovering.set(null);
  }

  /** Where on the seek bar a fraction of the title is. */
  private along(fraction: number): string {
    return `calc(${THUMB_RADIUS}px + (100% - ${2 * THUMB_RADIUS}px) * ${fraction})`;
  }

  protected scrub(event: Event): void {
    this.scrubbing.set(Number((event.target as HTMLInputElement).value));
  }

  protected seek(event: Event): void {
    this.scrubbing.set(null);
    this.player.seek(Number((event.target as HTMLInputElement).value));
  }

  protected volume(event: Event): void {
    this.player.setVolume(Number((event.target as HTMLInputElement).value));
  }

  protected label(track: Track, index: number): string {
    return track.label || (track.lang ? languageName(track.lang) : `Track ${index + 1}`);
  }

  protected toggleFullscreen(): void {
    // The whole document, so that menus and notices stay on top.
    const done = document.fullscreenElement
      ? document.exitFullscreen()
      : document.documentElement.requestFullscreen();
    void done?.catch(() => undefined);
  }

  protected togglePip(): void {
    const done: Promise<unknown> = document.pictureInPictureElement
      ? document.exitPictureInPicture()
      : this.player.video.requestPictureInPicture();
    void done.catch(() => undefined);
  }

  /** Subtitles off, or the first track there is back on. */
  private toggleSubtitles(): void {
    const first = this.player.textTracks()[0];
    if (first) {
      this.player.selectText(this.player.textTrack() ? '' : first.id);
    }
  }

  protected key(event: KeyboardEvent): void {
    if (
      !this.player.full() ||
      this.player.problem() ||
      event.defaultPrevented ||
      event.ctrlKey ||
      event.metaKey ||
      event.altKey
    ) {
      return;
    }
    const target = event.target as HTMLElement;
    const key = event.key.length === 1 ? event.key.toLowerCase() : event.key;
    // What has the focus keeps the keys that work it.
    if (target.closest?.('.menu, select, textarea, input:not([type=range])')) {
      return;
    }
    if (target.closest?.('input') && (key.startsWith('Arrow') || key === 'Home' || key === 'End')) {
      return;
    }
    if (target.closest?.('button, a') && (key === ' ' || key === 'Enter')) {
      return;
    }
    const actions: Record<string, () => void> = {
      ' ': () => this.player.toggle(),
      k: () => this.player.toggle(),
      ArrowLeft: () => this.player.skip(-SKIP_SECONDS),
      j: () => this.player.skip(-SKIP_SECONDS),
      ArrowRight: () => this.player.skip(SKIP_SECONDS),
      l: () => this.player.skip(SKIP_SECONDS),
      ArrowUp: () => this.player.setVolume(this.player.volume() + VOLUME_STEP),
      ArrowDown: () => this.player.setVolume(this.player.volume() - VOLUME_STEP),
      m: () => this.player.toggleMute(),
      f: () => this.toggleFullscreen(),
      p: () => this.togglePip(),
      c: () => this.toggleSubtitles(),
      Escape: () => this.minimize(),
    };
    const action = actions[key];
    if (action) {
      event.preventDefault();
      action();
      this.wake();
    }
  }
}
