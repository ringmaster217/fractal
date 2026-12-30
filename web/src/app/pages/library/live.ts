import { DestroyRef, inject, Injectable } from '@angular/core';
import { fromJson } from '@bufbuild/protobuf';
import { type Movie, MovieSchema } from '@gen/fractal/v1/movie_pb';
import { EpisodeSchema, type TvShow, TvShowSchema } from '@gen/fractal/v1/tv_pb';
import { type WatchState, WatchStateSchema } from '@gen/fractal/v1/watch_state_pb';

import { Auth } from '../../core/auth/auth';
import { Events, type ServerEvent } from '../../core/events';
import { type PagedList } from '../../core/paged-list';
import { Catalog } from './catalog';

/** New items arrive in bursts during a scan: read again at most this often. */
export const REFRESH_AFTER_MS = 2000;
const SHOWS_AFTER_MS = 500;

const read = { ignoreUnknownFields: true };

/**
 * Keeps lists up to date from the event stream. Events carry no watch state,
 * so what the viewer has watched is kept, and follows the viewer's own topic.
 */
@Injectable({ providedIn: 'root' })
export class LiveCatalog {
  private readonly events = inject(Events);
  private readonly auth = inject(Auth);
  private readonly catalog = inject(Catalog);

  /** Follows the movies of a list until the component goes. */
  movies(list: () => PagedList<Movie>, destroy = inject(DestroyRef)): void {
    const refresh = throttle(() => void list().refresh(), REFRESH_AFTER_MS, destroy);
    this.watch(['catalog/movies', ...this.watchStates()], destroy, {
      resync: refresh,
      event: (event) => {
        if (event.resourceType === 'Movie') {
          if (event.type === 'RESOURCE_CREATED') {
            refresh();
          } else if (event.type === 'RESOURCE_DELETED') {
            list().remove(event.resourceId!);
          } else if (event.type === 'RESOURCE_UPDATED') {
            const next = fromJson(MovieSchema, event.payload!, read);
            list().replace(next.id, (old) => ({ ...next, userState: old.userState }));
          }
        } else if (event.resourceType === 'WatchState') {
          const state = watchStateOf(event);
          const id = state?.item.case === 'movieId' ? state.item.value : event.resourceId!;
          const deleted = event.type === 'RESOURCE_DELETED';
          list().replace(id, (old) => ({ ...old, userState: deleted ? undefined : state }));
        }
      },
    });
  }

  /** Follows the shows of a list until the component goes. */
  shows(list: () => PagedList<TvShow>, destroy = inject(DestroyRef)): void {
    const refresh = throttle(() => void list().refresh(), REFRESH_AFTER_MS, destroy);
    // A show sums up its episodes and the viewer's progress, which only the
    // server works out: a show that something happened to is read again.
    const stale = new Set<string>();
    const reread = throttle(
      () => {
        for (const id of stale) {
          if (
            list()
              .items()
              .some((show) => show.id === id)
          ) {
            void this.catalog.show(id).then(
              (next) => list().replace(id, () => next),
              () => undefined,
            );
          }
        }
        stale.clear();
      },
      SHOWS_AFTER_MS,
      destroy,
    );
    const touched = (id: string | undefined) => {
      if (id) {
        stale.add(id);
        reread();
      }
    };
    this.watch(['catalog/tvShows', ...this.watchStates()], destroy, {
      resync: refresh,
      event: (event) => {
        switch (event.resourceType) {
          case 'TvShow':
            if (event.type === 'RESOURCE_CREATED') {
              refresh();
            } else if (event.type === 'RESOURCE_DELETED') {
              list().remove(event.resourceId!);
            } else {
              touched(fromJson(TvShowSchema, event.payload!, read).id);
            }
            break;
          case 'Episode':
            if (event.type !== 'RESOURCE_DELETED') {
              touched(fromJson(EpisodeSchema, event.payload!, read).tvShowId);
            }
            break;
          case 'WatchState': {
            const state = watchStateOf(event);
            touched(
              state?.item.case === 'tvShowId' ? state.item.value : state?.itemSummary?.tvShowId,
            );
            break;
          }
        }
      },
    });
  }

  /** The viewer's watch states, once it is known who that is. */
  watchStates(): string[] {
    const id = this.auth.user()?.id;
    return id ? [`users/${id}/watchStates`] : [];
  }

  private watch(topics: string[], destroy: DestroyRef, sink: Parameters<Events['watch']>[1]): void {
    destroy.onDestroy(this.events.watch(topics, sink));
  }
}

export function watchStateOf(event: ServerEvent): WatchState | undefined {
  return event.type === 'RESOURCE_DELETED'
    ? undefined
    : fromJson(WatchStateSchema, event.payload!, read);
}

/** Runs task once, a while after the first call of a burst. */
export function throttle(task: () => void, ms: number, destroy: DestroyRef): () => void {
  let timer: ReturnType<typeof setTimeout> | undefined;
  destroy.onDestroy(() => clearTimeout(timer));
  return () => {
    timer ??= setTimeout(() => {
      timer = undefined;
      task();
    }, ms);
  };
}
