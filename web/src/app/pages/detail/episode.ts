import { Component, computed, effect, inject, input, signal, untracked } from '@angular/core';
import { Title } from '@angular/platform-browser';
import { Router } from '@angular/router';
import { create } from '@bufbuild/protobuf';
import { Image_Type, ImageSetSchema, SetImageRequestSchema } from '@gen/fractal/v1/image_pb';
import { type Episode, EpisodeSchema, type TvShow, TvShowSchema } from '@gen/fractal/v1/tv_pb';

import { url } from '../../core/api/client';
import { formatDuration, seconds } from '../../shared/format';
import { Icon } from '../../shared/icon';
import { Actions, type MenuAction } from '../../shared/menu';
import { LiveCatalog } from '../library/live';
import { PlayButtons } from '../../player/play-buttons';
import { ArtworkDialog, type ArtworkRequest } from './artwork-dialog';
import { Credits } from './credits';
import { DerivedMedia } from './editors/derived';
import { EditDialog, type EditRequest } from './edit-dialog';
import {
  dateValue,
  field,
  minutesValue,
  parseDate,
  parseMinutes,
  update,
  wholeNumber,
} from './fields';
import { TitleHeader } from './header';
import { ItemPage } from './item-page';
import { MediaDetails } from './media-details';
import { follow, Loaded } from './resource';

export function episodeNumber(episode: Episode): string {
  const pad = (n: number) => String(n).padStart(2, '0');
  const end = episode.endEpisodeNumber ? `–E${pad(episode.endEpisodeNumber)}` : '';
  return `S${pad(episode.seasonNumber)}E${pad(episode.episodeNumber)}${end}`;
}

/** An episode's address where it can be changed, which is under its season. */
export function episodePath(episode: Episode): string {
  return url`/v1/tvShows/${episode.tvShowId}/seasons/${episode.seasonNumber}/episodes/${episode.id}`;
}

@Component({
  selector: 'app-episode-page',
  imports: [PlayButtons, Actions, Credits, DerivedMedia, Icon, MediaDetails, TitleHeader],
  templateUrl: './episode.html',
})
export class EpisodePage extends ItemPage {
  private readonly router = inject(Router);
  private readonly title = inject(Title);

  /** The ID in the route. */
  readonly episode = input.required<string>();

  protected readonly data = new Loaded<Episode>();
  /** The show it belongs to, for its name and its regulars. */
  protected readonly show = signal<TvShow | null>(null);

  protected readonly parent = computed(() => {
    const episode = this.data.value();
    const show = this.show();
    return episode && show ? { text: show.title, link: ['/tv', show.id] } : undefined;
  });

  protected readonly facts = computed(() => {
    const episode = this.data.value();
    if (!episode) {
      return [];
    }
    const length = seconds(episode.runtime) || seconds(episode.source?.duration);
    return [
      episodeNumber(episode),
      dateValue(episode.airDate),
      length ? formatDuration(length) : '',
    ].filter(Boolean);
  });

  /** The regulars, then who was only in this one. */
  protected readonly cast = computed(() => [
    ...(this.show()?.cast ?? []),
    ...(this.data.value()?.guestStars ?? []),
  ]);

  protected readonly ref = computed(() => {
    const episode = this.data.value();
    return episode
      ? {
          kind: 'episode' as const,
          id: episode.id,
          path: url`/v1/episodes/${episode.id}`,
          jobPath: episodePath(episode),
        }
      : null;
  });

  protected readonly menu = computed(() => {
    const actions: MenuAction[] = [];
    if (this.may.edit()) {
      actions.push(
        { id: 'edit', label: 'Edit metadata' },
        { id: 'artwork', label: 'Choose artwork' },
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
      this.episode();
      untracked(() => {
        this.data.clear();
        this.show.set(null);
        this.job.set(null);
        void this.load();
      });
    });
    follow(
      () => [`episodes/${this.episode()}`, ...live.watchStates()],
      () => void this.load(),
      (e) => e.resourceType !== 'WatchState' || e.resourceId === this.episode(),
    );
    follow(
      () => (this.may.transcode() ? ['transcodeJobs'] : []),
      () => void this.readJob('episodeId', this.episode()),
    );
  }

  protected async load(): Promise<void> {
    const id = this.episode();
    await this.data.load(() => this.api.get(EpisodeSchema, url`/v1/episodes/${id}`));
    const episode = this.data.value();
    if (!episode) {
      return;
    }
    try {
      const show = await this.api.get(TvShowSchema, url`/v1/tvShows/${episode.tvShowId}`);
      this.show.set(show);
      this.title.setTitle(`${show.title} ${episodeNumber(episode)} · Fractal`);
    } catch {
      // The episode stands on its own.
    }
    await this.readJob('episodeId', id);
  }

  protected async favorite(on: boolean): Promise<void> {
    if (await this.actions.favorite('episodeId', this.episode(), on)) {
      await this.load();
    }
  }

  protected async played(on: boolean): Promise<void> {
    if (await this.actions.played(this.episode(), on)) {
      await this.load();
    }
  }

  protected transcodeIt(): void {
    const episode = this.data.value()!;
    this.queueTranscode(episodePath(episode), episode.title);
  }

  protected async removeCopies(profileId: string): Promise<void> {
    if (await this.deleteCopies(episodePath(this.data.value()!), profileId)) {
      await this.load();
    }
  }

  protected async choose(action: string): Promise<void> {
    const episode = this.data.value()!;
    switch (action) {
      case 'edit':
        this.edit(episode);
        break;
      case 'artwork':
        this.artwork(episode);
        break;
      case 'delete':
        if (await this.actions.delete(episodePath(episode), episode.etag, episode.title)) {
          await this.router.navigate(['/tv', episode.tvShowId]);
        }
        break;
    }
  }

  private edit(episode: Episode): void {
    const request: EditRequest = {
      title: 'Edit metadata',
      locked: episode.metadataLocked,
      fields: [
        field('title', 'Title', episode.title),
        field('overview', 'Overview', episode.overview, 'textarea'),
        field('airDate', 'Air date', dateValue(episode.airDate), 'date'),
        field('runtime', 'Runtime in minutes', minutesValue(episode.runtime), 'number'),
        field('episodeNumber', 'Episode number', String(episode.episodeNumber), 'number'),
        field(
          'endEpisodeNumber',
          'Last episode, if the file holds several',
          episode.endEpisodeNumber ? String(episode.endEpisodeNumber) : '',
          'number',
        ),
        field('tmdbId', 'TMDB ID', episode.tmdbId ? String(episode.tmdbId) : '', 'number'),
      ],
      save: async (changed, locked) => {
        const { value, mask } = update(changed, locked, {
          airDate: parseDate,
          runtime: parseMinutes,
          episodeNumber: wholeNumber,
          endEpisodeNumber: wholeNumber,
          tmdbId: (v) => BigInt(wholeNumber(v)),
        });
        await this.api.patch(
          EpisodeSchema,
          episodePath(episode),
          { ...value, etag: episode.etag },
          mask,
        );
        await this.load();
      },
    };
    this.dialogs.open(EditDialog, request, '36rem');
  }

  private artwork(episode: Episode): void {
    const request: ArtworkRequest = {
      title: 'Choose artwork',
      types: [Image_Type.STILL],
      images: episode.images ?? create(ImageSetSchema),
      set: async (type, source) => {
        await this.api.post(EpisodeSchema, `${episodePath(episode)}:setImage`, {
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
