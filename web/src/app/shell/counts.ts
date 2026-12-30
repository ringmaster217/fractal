import { inject, Injectable, signal } from '@angular/core';
import {
  ListTranscodeJobsResponseSchema,
  TranscodeJob_State,
} from '@gen/fractal/v1/transcode_job_pb';
import {
  ContinueWatchingItem_Reason,
  ListContinueWatchingResponseSchema,
} from '@gen/fractal/v1/watch_state_pb';
import { Permission } from '@gen/fractal/v1/user_pb';

import { ApiClient } from '../core/api/client';
import { Auth } from '../core/auth/auth';
import { Catalog } from '../pages/library/catalog';

/** How new counts as recently added. */
const RECENT_MS = 7 * 24 * 3600 * 1000;

export interface Count {
  value?: number;
  /** Something new, without saying how much. */
  dot?: boolean;
}

/** The numbers the panel shows beside its views. */
@Injectable({ providedIn: 'root' })
export class Counts {
  private readonly api = inject(ApiClient);
  private readonly auth = inject(Auth);
  private readonly catalog = inject(Catalog);

  /** By the panel item's path. */
  readonly counts = signal<Record<string, Count>>({});

  /** Reads those of a section of the panel; failures leave what was there. */
  async load(section: string): Promise<void> {
    const needed = section === 'jobs' ? Permission.TRANSCODE_MANAGE : Permission.LIBRARY_READ;
    if (!this.auth.can(needed)) {
      return;
    }
    const one = { pageSize: 1 };
    const total = (path: string, page: Promise<{ totalSize?: number }>) =>
      page.then((r) => this.set(path, { value: r.totalSize ?? 0 }));
    const states = (path: string, filter: string) =>
      total(path, this.catalog.watchStates(filter, '', undefined, 1));
    const added = () => new Date(Date.now() - RECENT_MS).toISOString();

    const jobs = (path: string, state: TranscodeJob_State) =>
      total(
        path,
        this.api.get(ListTranscodeJobsResponseSchema, '/v1/transcodeJobs', {
          query: { ...one, filter: `state = ${TranscodeJob_State[state]}` },
        }),
      );

    switch (section) {
      case 'jobs':
        await Promise.allSettled([
          jobs('jobs', TranscodeJob_State.RUNNING),
          jobs('jobs/queued', TranscodeJob_State.QUEUED),
          jobs('jobs/failed', TranscodeJob_State.FAILED),
        ]);
        break;
      case 'movies':
        await Promise.allSettled([
          total('movies', this.catalog.movies(one)),
          total(
            'movies/unwatched',
            this.catalog.movies({ ...one, filter: 'userState.played = false' }),
          ),
          states('movies/favorites', 'favorite = true AND movieId != ""'),
          this.catalog
            .movies({ ...one, filter: `createTime >= "${added()}"` })
            .then((r) => this.set('movies/recent', { dot: !!r.totalSize })),
        ]);
        break;
      case 'tv':
        await Promise.allSettled([
          total('tv', this.catalog.shows(one)),
          total('tv/continuing', this.catalog.shows({ ...one, filter: 'status = RETURNING' })),
          total(
            'tv/unwatched',
            this.catalog.shows({ ...one, filter: 'userState.unwatchedEpisodeCount > 0' }),
          ),
          states('tv/favorites', 'favorite = true AND tvShowId != ""'),
        ]);
        break;
      case 'home':
        await Promise.allSettled([
          this.api
            .get(ListContinueWatchingResponseSchema, '/v1/users/me/continueWatching', {
              query: { pageSize: 100 },
            })
            .then(({ items }) => {
              const of = (reason: ContinueWatchingItem_Reason) =>
                items.filter((i) => i.reason === reason).length;
              this.set('home/continue', { value: of(ContinueWatchingItem_Reason.IN_PROGRESS) });
              this.set('home/next-up', { value: of(ContinueWatchingItem_Reason.NEXT_UP) });
            }),
          states('home/favorites', 'favorite = true'),
          this.catalog
            .movies({ ...one, filter: `createTime >= "${added()}"` })
            .then((r) => this.set('home/recent', { dot: !!r.totalSize })),
        ]);
        break;
    }
  }

  private set(path: string, count: Count): void {
    this.counts.update((counts) => ({ ...counts, [path]: count }));
  }
}
