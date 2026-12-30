import { Component, computed, effect, inject, input, untracked } from '@angular/core';
import { Title } from '@angular/platform-browser';
import { Router } from '@angular/router';
import { Image_Type, ImageSetSchema } from '@gen/fractal/v1/image_pb';
import { SetImageRequestSchema } from '@gen/fractal/v1/image_pb';
import { type Movie, MovieSchema } from '@gen/fractal/v1/movie_pb';
import { create } from '@bufbuild/protobuf';

import { url } from '../../core/api/client';
import { Auth } from '../../core/auth/auth';
import { formatDuration, seconds } from '../../shared/format';
import { Icon } from '../../shared/icon';
import { Actions, type MenuAction } from '../../shared/menu';
import { LiveCatalog } from '../library/live';
import { PlayButtons } from '../../player/play-buttons';
import { type ArtworkRequest, ArtworkDialog } from './artwork-dialog';
import { Credits } from './credits';
import { DerivedMedia } from './editors/derived';
import { EditDialog, type EditRequest } from './edit-dialog';
import {
  dateValue,
  field,
  minutesValue,
  parseDate,
  parseList,
  parseMinutes,
  update,
  wholeNumber,
} from './fields';
import { type LinkedText, TitleHeader } from './header';
import { ItemPage } from './item-page';
import { MediaDetails } from './media-details';
import { follow, Loaded } from './resource';

@Component({
  selector: 'app-movie-page',
  imports: [PlayButtons, Actions, Credits, DerivedMedia, Icon, MediaDetails, TitleHeader],
  templateUrl: './movie.html',
})
export class MoviePage extends ItemPage {
  private readonly router = inject(Router);
  private readonly title = inject(Title);
  private readonly auth = inject(Auth);

  /** The ID in the route. */
  readonly movie = input.required<string>();

  protected readonly data = new Loaded<Movie>();

  protected readonly facts = computed(() => {
    const movie = this.data.value();
    if (!movie) {
      return [];
    }
    const length = seconds(movie.runtime) || seconds(movie.source?.duration);
    return [
      movie.releaseDate?.year ? String(movie.releaseDate.year) : '',
      length ? formatDuration(length) : '',
      movie.contentRating,
      movie.originalTitle !== movie.title ? movie.originalTitle : '',
      movie.studios.join(', '),
    ].filter(Boolean);
  });

  protected readonly genres = computed<LinkedText[]>(() =>
    (this.data.value()?.genres ?? []).map((genre) => ({
      text: genre,
      link: ['/movies'],
      query: { genre },
    })),
  );

  protected readonly ref = computed(() => {
    const movie = this.data.value();
    const path = movie && url`/v1/movies/${movie.id}`;
    return movie ? { kind: 'movie' as const, id: movie.id, path: path!, jobPath: path! } : null;
  });

  protected readonly menu = computed(() => {
    const actions: MenuAction[] = [];
    if (this.may.edit()) {
      actions.push(
        { id: 'edit', label: 'Edit metadata' },
        { id: 'artwork', label: 'Choose artwork' },
        { id: 'refresh', label: 'Refresh metadata', disabled: this.data.value()?.metadataLocked },
      );
    }
    if (this.may.remove()) {
      actions.push({ id: 'delete', label: 'Delete', danger: true });
    }
    return actions;
  });

  constructor() {
    super();
    const live = inject(LiveCatalog);
    effect(() => {
      this.movie();
      untracked(() => {
        this.data.clear();
        this.job.set(null);
        void this.load();
      });
    });
    follow(
      () => [`movies/${this.movie()}`, ...live.watchStates()],
      () => void this.load(),
      (e) => e.resourceType !== 'WatchState' || e.resourceId === this.movie(),
    );
    follow(
      () => (this.may.transcode() ? ['transcodeJobs'] : []),
      () => void this.readJob('movieId', this.movie()),
    );
  }

  protected async load(): Promise<void> {
    const id = this.movie();
    await this.data.load(() => this.fetch(id));
    const movie = this.data.value();
    if (movie) {
      this.title.setTitle(`${movie.title} · Fractal`);
      await this.readJob('movieId', id);
    }
  }

  private fetch(id: string): Promise<Movie> {
    return this.api.get(MovieSchema, url`/v1/movies/${id}`);
  }

  private path(): string {
    return url`/v1/movies/${this.movie()}`;
  }

  protected async favorite(on: boolean): Promise<void> {
    if (await this.actions.favorite('movieId', this.movie(), on)) {
      await this.load();
    }
  }

  protected async played(on: boolean): Promise<void> {
    if (await this.actions.played(this.movie(), on)) {
      await this.load();
    }
  }

  protected transcodeIt(): void {
    this.queueTranscode(this.path(), this.data.value()!.title);
  }

  protected async removeCopies(profileId: string): Promise<void> {
    if (await this.deleteCopies(this.path(), profileId)) {
      await this.load();
    }
  }

  protected async choose(action: string): Promise<void> {
    const movie = this.data.value()!;
    switch (action) {
      case 'edit':
        this.edit(movie);
        break;
      case 'artwork':
        this.artwork(movie);
        break;
      case 'refresh':
        if (await this.actions.refresh(this.path())) {
          await this.load();
        }
        break;
      case 'delete':
        if (await this.actions.delete(this.path(), movie.etag, movie.title)) {
          await this.router.navigateByUrl('/movies');
        }
        break;
    }
  }

  private edit(movie: Movie): void {
    const request: EditRequest = {
      title: 'Edit metadata',
      locked: movie.metadataLocked,
      fields: [
        field('title', 'Title', movie.title),
        field('sortTitle', 'Sort title', movie.sortTitle),
        field('originalTitle', 'Original title', movie.originalTitle),
        field('tagline', 'Tagline', movie.tagline),
        field('overview', 'Overview', movie.overview, 'textarea'),
        field('releaseDate', 'Release date', dateValue(movie.releaseDate), 'date'),
        field('runtime', 'Runtime in minutes', minutesValue(movie.runtime), 'number'),
        field('genres', 'Genres', movie.genres.join(', '), 'list'),
        field('studios', 'Studios', movie.studios.join(', '), 'list'),
        field('contentRating', 'Content rating', movie.contentRating),
        field('tmdbId', 'TMDB ID', movie.tmdbId ? String(movie.tmdbId) : '', 'number'),
        field('imdbId', 'IMDb ID', movie.imdbId),
      ],
      save: async (changed, locked) => {
        const { value, mask } = update(changed, locked, {
          releaseDate: parseDate,
          runtime: parseMinutes,
          genres: parseList,
          studios: parseList,
          tmdbId: (v) => BigInt(wholeNumber(v)),
        });
        await this.api.patch(MovieSchema, this.path(), { ...value, etag: movie.etag }, mask);
        await this.load();
      },
    };
    this.dialogs.open(EditDialog, request, '36rem');
  }

  private artwork(movie: Movie): void {
    const request: ArtworkRequest = {
      title: 'Choose artwork',
      types: [Image_Type.POSTER, Image_Type.BACKDROP, Image_Type.LOGO, Image_Type.BANNER],
      images: movie.images ?? create(ImageSetSchema),
      set: async (type, source) => {
        await this.api.post(MovieSchema, `${this.path()}:setImage`, {
          schema: SetImageRequestSchema,
          value: { type, source },
        });
        await this.load();
        return this.data.value()?.images;
      },
    };
    this.dialogs.open(ArtworkDialog, request, '40rem');
  }
}
