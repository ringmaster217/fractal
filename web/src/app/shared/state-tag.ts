import { Component, computed, input } from '@angular/core';

export type Tone = 'success' | 'warn' | 'danger' | 'accent' | 'neutral';

const TONES: Record<string, [Tone, boolean?]> = {
  RUNNING: ['success', true],
  PLAYING: ['success', true],
  BUSY: ['success', true],
  OK: ['success'],
  READY: ['success'],
  IDLE: ['neutral'],
  SCANNING: ['accent', true],
  TRANSCODING: ['accent', true],
  BUFFERING: ['accent', true],
  IN_PROGRESS: ['accent', true],
  REGISTERING: ['accent', true],
  PAUSED: ['warn'],
  STALE: ['warn'],
  DEGRADED: ['warn'],
  DRAINING: ['warn'],
  WARNING: ['warn'],
  PARTIAL: ['warn'],
  FAILED: ['danger'],
  ERROR: ['danger'],
  UNHEALTHY: ['danger'],
  UNREACHABLE: ['danger'],
  TERMINATED: ['danger'],
};

const CLASSES: Record<Tone, string> = {
  success: 'bg-success/12 text-success',
  warn: 'bg-warn/12 text-warn',
  danger: 'bg-danger/12 text-danger',
  accent: 'bg-accent-soft text-accent-fg',
  neutral: 'bg-faint text-muted',
};

/** A state, named as the API names it. */
@Component({
  selector: 'app-state-tag',
  host: {
    class: 'inline-flex items-center gap-1 rounded-sm px-1.5 py-px text-[11px] font-semibold',
    '[class]': 'classes()',
  },
  template: `
    @if (style()[1]) {
      <span class="size-1 animate-pulse rounded-full bg-current" aria-hidden="true"></span>
    }
    {{ text() }}
  `,
})
export class StateTag {
  /** The name of an enum value, such as NOT_TRANSCODED. */
  readonly state = input.required<string>();
  readonly tone = input<Tone>();

  protected readonly style = computed(() => TONES[this.state()] ?? (['neutral'] as const));
  protected readonly classes = computed(() => CLASSES[this.tone() ?? this.style()[0]]);
  protected readonly text = computed(() => this.state().replaceAll('_', ' '));
}
