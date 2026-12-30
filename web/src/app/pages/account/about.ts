import { Component, inject } from '@angular/core';

import { Server } from '../../core/server';
import { Logo } from '../../shared/logo';

/** What this is, and what it is made with. */
@Component({
  selector: 'app-about',
  imports: [Logo],
  template: `
    <div class="flex max-w-lg flex-col gap-4 text-xs">
      <div class="flex items-center gap-3">
        <app-logo [size]="32" />
        <div>
          <p class="text-sm font-semibold">Fractal</p>
          @if (server.info(); as info) {
            <p class="font-mono text-muted">Version {{ info.version }}</p>
          }
        </div>
      </div>
      @if (server.info()?.serverName; as name) {
        <p>This server is called {{ name }}.</p>
      }
      <section aria-labelledby="credits-heading" class="flex flex-col gap-1.5">
        <h2 id="credits-heading" class="group-label">Metadata</h2>
        <p>This product uses the TMDB API but is not endorsed or certified by TMDB.</p>
        <p class="text-muted">
          Film and television information and artwork come from
          <a
            class="rounded text-accent-fg underline"
            href="https://www.themoviedb.org/"
            target="_blank"
            rel="noreferrer"
            >The Movie Database (TMDB)</a
          >.
        </p>
      </section>
    </div>
  `,
})
export class About {
  protected readonly server = inject(Server);

  constructor() {
    void this.server.load().catch(() => undefined);
  }
}
