import { inject, Injectable } from '@angular/core';
import {
  BatchGetMoviesResponseSchema,
  ListMoviesResponseSchema,
  type Movie,
  MovieSchema,
} from '@gen/fractal/v1/movie_pb';
import { ListTvShowsResponseSchema, type TvShow, TvShowSchema } from '@gen/fractal/v1/tv_pb';
import { ListWatchStatesResponseSchema } from '@gen/fractal/v1/watch_state_pb';

import { ApiClient, url } from '../../core/api/client';
import { type Page } from '../../core/paged-list';

export const PAGE_SIZE = 100;

export interface ListRequest {
  filter?: string;
  orderBy?: string;
  pageSize?: number;
  pageToken?: string;
  signal?: AbortSignal;
}

/** The catalog reads the list pages share. */
@Injectable({ providedIn: 'root' })
export class Catalog {
  private readonly api = inject(ApiClient);

  async movies({ signal, ...query }: ListRequest): Promise<Page<Movie>> {
    const response = await this.api.get(ListMoviesResponseSchema, '/v1/movies', {
      query: { pageSize: PAGE_SIZE, ...query },
      signal,
    });
    const { movies: items, nextPageToken, totalSize } = response;
    return { items, nextPageToken, totalSize };
  }

  async shows({ signal, ...query }: ListRequest): Promise<Page<TvShow>> {
    const response = await this.api.get(ListTvShowsResponseSchema, '/v1/tvShows', {
      query: { pageSize: PAGE_SIZE, ...query },
      signal,
    });
    const { tvShows: items, nextPageToken, totalSize } = response;
    return { items, nextPageToken, totalSize };
  }

  movie(id: string, signal?: AbortSignal): Promise<Movie> {
    return this.api.get(MovieSchema, url`/v1/movies/${id}`, { signal });
  }

  show(id: string, signal?: AbortSignal): Promise<TvShow> {
    return this.api.get(TvShowSchema, url`/v1/tvShows/${id}`, { signal });
  }

  /** The user's watch states that a filter picks, newest first. */
  watchStates(filter: string, pageToken: string, signal?: AbortSignal, pageSize = PAGE_SIZE) {
    return this.api.get(ListWatchStatesResponseSchema, '/v1/users/me/watchStates', {
      query: { filter, pageSize, pageToken, orderBy: 'updateTime desc' },
      signal,
    });
  }

  async favoriteMovies(pageToken: string, signal?: AbortSignal): Promise<Page<Movie>> {
    const states = await this.watchStates('favorite = true AND movieId != ""', pageToken, signal);
    let items: Movie[] = [];
    if (states.watchStates.length) {
      const query = new URLSearchParams(states.watchStates.map((s) => ['ids', s.id]));
      const response = await this.api.get(
        BatchGetMoviesResponseSchema,
        `/v1/movies:batchGet?${query}`,
        { signal },
      );
      items = response.movies;
    }
    return { items, nextPageToken: states.nextPageToken, totalSize: states.totalSize };
  }

  async favoriteShows(pageToken: string, signal?: AbortSignal): Promise<Page<TvShow>> {
    const states = await this.watchStates('favorite = true AND tvShowId != ""', pageToken, signal);
    // One that has gone meanwhile is left out.
    const shows = await Promise.allSettled(states.watchStates.map((s) => this.show(s.id, signal)));
    const items = shows.filter((s) => s.status === 'fulfilled').map((s) => s.value);
    return { items, nextPageToken: states.nextPageToken, totalSize: states.totalSize };
  }
}
