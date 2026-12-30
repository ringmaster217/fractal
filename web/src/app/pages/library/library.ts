import {
  Component,
  computed,
  DestroyRef,
  inject,
  signal,
  untracked,
  viewChild,
  effect,
} from '@angular/core';
import { toSignal } from '@angular/core/rxjs-interop';
import { ActivatedRoute, Router } from '@angular/router';
import { type Movie } from '@gen/fractal/v1/movie_pb';
import { type TvShow } from '@gen/fractal/v1/tv_pb';

import { ListMemory } from '../../core/list-memory';
import { PagedList, type PagedSnapshot } from '../../core/paged-list';
import { PosterCard } from '../../shared/cards';
import { Icon } from '../../shared/icon';
import { MediaGrid } from '../../shared/media-grid';
import { Player } from '../../player/player';
import { Catalog } from './catalog';
import {
  CODECS,
  FILTER_NAMES,
  filterOf,
  type Filters,
  HDR,
  type Kind,
  readFilters,
  SORTS,
  STATUSES,
  type View,
} from './filters';
import { LiveCatalog } from './live';
import { moviePoster, type Poster, showPoster } from './models';

interface Left {
  list: PagedSnapshot<Movie | TvShow>;
  offset: number;
}

/** A grid of films or shows: all of them, or one of the panel's views. */
@Component({
  selector: 'app-library',
  imports: [Icon, MediaGrid, PosterCard],
  host: { class: 'flex h-full flex-col' },
  templateUrl: './library.html',
})
export class Library {
  protected readonly player = inject(Player);
  private readonly route = inject(ActivatedRoute);
  private readonly router = inject(Router);
  private readonly catalog = inject(Catalog);
  private readonly memory = inject(ListMemory);

  protected readonly kind = this.route.snapshot.data['kind'] as Kind;
  protected readonly view = this.route.snapshot.data['view'] as View;
  protected readonly heading = this.route.snapshot.title ?? '';

  protected readonly sorts = SORTS[this.kind];
  protected readonly hdr = HDR;
  protected readonly codecs = CODECS;
  protected readonly statuses = STATUSES;
  /** Favorites are a list of their own, in the order they were marked. */
  protected readonly filterable = this.view !== 'favorites';

  private readonly params = toSignal(this.route.queryParamMap, { requireSync: true });
  protected readonly filters = computed(() => readFilters(this.kind, this.view, this.params()));
  protected readonly filtered = computed(() => FILTER_NAMES.some((name) => this.filters()[name]));
  private readonly opened = signal(false);
  protected readonly filtersShown = computed(() => this.opened() || this.filtered());

  private readonly list = signal(new PagedList<Movie | TvShow>(() => Promise.reject()));
  protected readonly start = signal(0);
  protected readonly posters = computed<Poster[]>(() => {
    const items = this.list().items();
    return this.kind === 'movies'
      ? (items as Movie[]).map(moviePoster)
      : (items as TvShow[]).map(showPoster);
  });
  protected readonly total = computed(() => this.list().total());
  protected readonly loading = computed(() => this.list().loading());
  protected readonly error = computed(() => this.list().error());
  protected readonly noun = computed(() => {
    const one = this.total() === 1;
    return this.kind === 'movies' ? (one ? 'movie' : 'movies') : one ? 'show' : 'shows';
  });

  private readonly grid = viewChild<MediaGrid<Poster>>(MediaGrid);
  private shown = '';

  constructor() {
    const live = inject(LiveCatalog);
    if (this.kind === 'movies') {
      live.movies(() => this.list() as unknown as PagedList<Movie>);
    } else {
      live.shows(() => this.list() as unknown as PagedList<TvShow>);
    }
    inject(DestroyRef).onDestroy(() => this.leave());
    // The URL says what to show: on arrival, and whenever a filter changes it.
    effect(() => {
      const filters = this.filters();
      untracked(() => this.show(filters));
    });
  }

  protected more(): void {
    void this.list().more();
  }

  /** Puts a choice in the URL; the list follows. */
  protected set(name: keyof Filters, value: string): void {
    const fallback = this.view === 'recent' ? 'createTime desc' : 'sortTitle';
    void this.router.navigate([], {
      relativeTo: this.route,
      queryParams: { [name]: value === '' || value === fallback ? null : value.trim() },
      queryParamsHandling: 'merge',
    });
  }

  protected clear(): void {
    this.opened.set(false);
    void this.router.navigate([], {
      relativeTo: this.route,
      queryParams: Object.fromEntries(FILTER_NAMES.map((name) => [name, null])),
      queryParamsHandling: 'merge',
    });
  }

  protected toggleFilters(): void {
    this.opened.set(!this.filtersShown());
  }

  private show(filters: Filters): void {
    this.leave();
    this.list().cancel();
    this.shown = this.router.url;
    const list = new PagedList<Movie | TvShow>((pageToken, signal) =>
      this.read(filters, pageToken, signal),
    );
    const left = this.memory.recall<Left>(this.shown);
    this.start.set(left?.offset ?? 0);
    this.list.set(list);
    if (left) {
      list.restore(left.list);
      // What was left may be out of date.
      void list.refresh();
    } else {
      void list.more();
    }
  }

  private read(filters: Filters, pageToken: string, signal: AbortSignal) {
    if (this.view === 'favorites') {
      return this.kind === 'movies'
        ? this.catalog.favoriteMovies(pageToken, signal)
        : this.catalog.favoriteShows(pageToken, signal);
    }
    const request = {
      filter: filterOf(this.kind, this.view, filters),
      orderBy: filters.sort,
      pageToken,
      signal,
    };
    return this.kind === 'movies' ? this.catalog.movies(request) : this.catalog.shows(request);
  }

  private leave(): void {
    if (this.shown && this.list().items().length) {
      this.memory.save(this.shown, {
        list: this.list().snapshot(),
        offset: this.grid()?.offset ?? 0,
      } satisfies Left);
    }
  }
}
