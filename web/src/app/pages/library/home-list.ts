import { Component, computed, DestroyRef, inject, signal } from '@angular/core';
import { ActivatedRoute } from '@angular/router';
import { type Movie } from '@gen/fractal/v1/movie_pb';
import { type TvShow } from '@gen/fractal/v1/tv_pb';
import {
  ContinueWatchingItem_Reason,
  ListContinueWatchingResponseSchema,
  type WatchState,
} from '@gen/fractal/v1/watch_state_pb';

import { ApiClient } from '../../core/api/client';
import { errorMessage } from '../../core/api/errors';
import { Events } from '../../core/events';
import { BackdropCard, PosterCard } from '../../shared/cards';
import { Player } from '../../player/player';
import { Catalog } from './catalog';
import { LiveCatalog, throttle } from './live';
import { moviePoster, type Poster, showPoster } from './models';
import { type Resume, resumeCard } from './resume';

export type HomeView = 'continue' | 'next-up' | 'recent' | 'favorites';

const AGAIN_AFTER_MS = 2000;

/** What one read of the page brings: wide cards, posters or both. */
interface Group {
  heading?: string;
  wide?: Resume[];
  posters?: Poster[];
}

const EMPTY: Record<HomeView, string> = {
  continue: 'What you start watching appears here.',
  'next-up': 'The next episode of each show you are watching appears here.',
  recent: 'Nothing has been added yet.',
  favorites: 'No favorites yet. Mark a title as a favorite from its page.',
};

/** The home panel's lists. */
@Component({
  selector: 'app-home-list',
  imports: [BackdropCard, PosterCard],
  templateUrl: './home-list.html',
})
export class HomeList {
  protected readonly player = inject(Player);
  private readonly api = inject(ApiClient);
  private readonly catalog = inject(Catalog);
  private readonly route = inject(ActivatedRoute);

  private readonly view = this.route.snapshot.data['view'] as HomeView;
  protected readonly heading = this.route.snapshot.title ?? '';
  protected readonly empty = EMPTY[this.view];

  protected readonly groups = signal<Group[] | null>(null);
  protected readonly error = signal('');
  protected readonly more = signal(false);
  protected readonly isEmpty = computed(() =>
    (this.groups() ?? []).every((g) => !g.wide?.length && !g.posters?.length),
  );

  /** How many pages of favorites or of things to continue are shown. */
  private pages = 1;
  private asked = 0;

  constructor() {
    void this.load();
    const destroy = inject(DestroyRef);
    const again = throttle(() => void this.load(), AGAIN_AFTER_MS, destroy);
    const topics = ['catalog', ...inject(LiveCatalog).watchStates()];
    destroy.onDestroy(inject(Events).watch(topics, { resync: again, event: again }));
  }

  protected showMore(): void {
    this.pages++;
    void this.load();
  }

  protected async load(): Promise<void> {
    const asked = ++this.asked;
    try {
      const { groups, more } = await this.read();
      if (asked === this.asked) {
        this.groups.set(groups);
        this.more.set(more);
        this.error.set('');
      }
    } catch (error) {
      if (asked === this.asked) {
        this.error.set(errorMessage(error));
      }
    }
  }

  private async read(): Promise<{ groups: Group[]; more: boolean }> {
    switch (this.view) {
      case 'continue':
      case 'next-up':
        return this.readContinue();
      case 'recent':
        return this.readRecent();
      case 'favorites':
        return this.readFavorites();
    }
  }

  private async readContinue() {
    const reason =
      this.view === 'continue'
        ? ContinueWatchingItem_Reason.IN_PROGRESS
        : ContinueWatchingItem_Reason.NEXT_UP;
    const wide: Resume[] = [];
    let pageToken = '';
    for (let page = 0; page < this.pages; page++) {
      const response = await this.api.get(
        ListContinueWatchingResponseSchema,
        '/v1/users/me/continueWatching',
        { query: { pageSize: 100, pageToken } },
      );
      wide.push(...response.items.filter((i) => i.reason === reason).map(resumeCard));
      pageToken = response.nextPageToken;
      if (!pageToken) {
        break;
      }
    }
    return { groups: [{ wide }], more: !!pageToken };
  }

  private async readRecent() {
    const request = { orderBy: 'createTime desc', pageSize: 40 };
    const [movies, shows] = await Promise.all([
      this.catalog.movies(request),
      this.catalog.shows(request),
    ]);
    const groups = [
      { heading: 'Movies', posters: movies.items.map(moviePoster) },
      { heading: 'Shows', posters: shows.items.map(showPoster) },
    ];
    return { groups: groups.filter((g) => g.posters.length), more: false };
  }

  private async readFavorites() {
    const states: WatchState[] = [];
    let pageToken = '';
    for (let page = 0; page < this.pages; page++) {
      const response = await this.catalog.watchStates('favorite = true', pageToken, undefined, 40);
      states.push(...response.watchStates);
      pageToken = response.nextPageToken;
      if (!pageToken) {
        break;
      }
    }
    // One that has gone meanwhile is left out.
    const found = async <T>(reads: Promise<T>[]) =>
      (await Promise.allSettled(reads)).flatMap((r) => (r.status === 'fulfilled' ? [r.value] : []));
    const of = (kind: WatchState['item']['case']) => states.filter((s) => s.item.case === kind);
    const [movies, shows] = await Promise.all([
      found<Movie>(of('movieId').map((s) => this.catalog.movie(s.id))),
      found<TvShow>(of('tvShowId').map((s) => this.catalog.show(s.id))),
    ]);
    // An episode's watch state says enough about it to make a card.
    const episodes = of('episodeId').map<Resume>((s) => ({
      id: s.id,
      title: s.itemSummary?.title ?? '',
      subtitle: s.itemSummary?.subtitle ?? '',
      note: '',
      image: s.itemSummary?.poster,
      link: ['/episodes', s.id],
      play: { kind: 'episode', id: s.id },
      progress: s.played ? 0 : s.percentComplete,
    }));
    const groups: Group[] = [
      { heading: 'Movies', posters: movies.map(moviePoster) },
      { heading: 'Shows', posters: shows.map(showPoster) },
      { heading: 'Episodes', wide: episodes },
    ];
    return {
      groups: groups.filter((g) => g.posters?.length || g.wide?.length),
      more: !!pageToken,
    };
  }
}
