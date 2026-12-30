import { Component, DestroyRef, inject, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { HealthCheck_Status as Status, HealthSchema } from '@gen/fractal/v1/health_pb';

import { ApiClient } from '../core/api/client';

const EVERY_MS = 30_000;

const WORDS: Record<Status, { label: string; dot: string }> = {
  [Status.STATUS_UNSPECIFIED]: { label: '', dot: 'bg-muted' },
  [Status.OK]: { label: 'Healthy', dot: 'bg-success' },
  [Status.DEGRADED]: { label: 'Degraded', dot: 'bg-warn' },
  [Status.FAILED]: { label: 'Unhealthy', dot: 'bg-danger' },
  [Status.RUNNING]: { label: 'Starting', dot: 'bg-accent' },
};

/** The server's health in the top bar, for those who may read it. */
@Component({
  selector: 'app-health-dot',
  imports: [RouterLink],
  template: `
    @if (status(); as s) {
      <a
        routerLink="/admin/health"
        class="flex items-center gap-1.5 rounded px-1.5 py-1 text-[11px] text-muted hover:bg-faint"
      >
        <span class="size-2 rounded-full" [class]="words[s].dot" aria-hidden="true"></span>
        <span class="max-sm:sr-only">{{ words[s].label }}</span>
      </a>
    }
  `,
})
export class HealthDot {
  private readonly api = inject(ApiClient);

  protected readonly words = WORDS;
  protected readonly status = signal<Status | null>(null);

  constructor() {
    const timer = setInterval(() => void this.load(), EVERY_MS);
    inject(DestroyRef).onDestroy(() => clearInterval(timer));
    void this.load();
  }

  private async load(): Promise<void> {
    try {
      this.status.set((await this.api.get(HealthSchema, '/v1/health')).status);
    } catch {
      // Nothing to say: the page it leads to would tell why.
      this.status.set(null);
    }
  }
}
