import { Component, computed, effect, inject, input, untracked } from '@angular/core';
import { DetectSeasonMarkersRequestSchema } from '@gen/fractal/v1/marker_pb';
import { toSignal } from '@angular/core/rxjs-interop';
import { Title } from '@angular/platform-browser';
import { ActivatedRoute, Router, RouterLink } from '@angular/router';
import { create } from '@bufbuild/protobuf';
import { Image_Type, ImageSetSchema, SetImageRequestSchema } from '@gen/fractal/v1/image_pb';
import {
  TranscodeFanOutResponseSchema,
  TranscodeSeasonRequestSchema,
  TranscodeTvShowRequestSchema,
} from '@gen/fractal/v1/transcode_job_pb';
import {
  type Episode,
  ListEpisodesResponseSchema,
  ListSeasonsResponseSchema,
  type Season,
  SeasonSchema,
  type TvShow,
  TvShow_Status,
  TvShowSchema,
} from '@gen/fractal/v1/tv_pb';

import { ApiClient, url } from '../../core/api/client';
import { errorMessage } from '../../core/api/errors';
import { Dialogs } from '../../shared/dialog';
import { Icon } from '../../shared/icon';
import { AppImage } from '../../shared/image';
import { Actions, type MenuAction } from '../../shared/menu';
import { StateTag } from '../../shared/state-tag';
import { Toasts } from '../../shared/toasts';
import { LiveCatalog } from '../library/live';
import { Player } from '../../player/player';
import { playability } from './playability';
import { TitleActions } from './actions';
import { ArtworkDialog, type ArtworkRequest } from './artwork-dialog';
import { Credits } from './credits';
import { EditDialog, type EditRequest } from './edit-dialog';
import { episodeNumber } from './episode';
import { dateValue, field, parseDate, parseList, update, wholeNumber } from './fields';
import { type LinkedText, TitleHeader } from './header';
import { TitlePermissions } from './item-page';
import { follow, Loaded } from './resource';
import { type TranscodeChoice, TranscodeDialog, type TranscodeRequest } from './transcode-dialog';

interface Show {
  show: TvShow;
  seasons: Season[];
}

const EPISODE_PAGES = 20;

const PLAYBACK = ['', 'NOT_TRANSCODED', 'TRANSCODING', 'PARTIAL', '', 'STALE'];

@Component({
  selector: 'app-show-page',
  imports: [Actions, AppImage, Credits, Icon, RouterLink, StateTag, TitleHeader],
  templateUrl: './show.html',
})
export class ShowPage {
  private readonly api = inject(ApiClient);
  private readonly router = inject(Router);
  private readonly route = inject(ActivatedRoute);
  private readonly title = inject(Title);
  private readonly dialogs = inject(Dialogs);
  private readonly toasts = inject(Toasts);
  private readonly actions = inject(TitleActions);
  protected readonly may = new TitlePermissions();

  /** The ID in the route. */
  readonly show = input.required<string>();

  protected readonly data = new Loaded<Show>();
  protected readonly episodes = new Loaded<Episode[]>();
  protected readonly number = episodeNumber;
  private readonly player = inject(Player);

  /** The episode to watch next, if it is on show and can be played. */
  protected readonly nextUp = computed(() => {
    const next = this.data.value()?.show.userState?.nextUpEpisodeId;
    return this.episodes.value()?.find((e) => e.id === next && this.playable(e));
  });

  protected playable(episode: Episode): boolean {
    return playability(episode.source, episode.playback).playable;
  }

  protected play(episode: Episode): void {
    void this.player.play({ kind: 'episode', id: episode.id });
  }

  private readonly params = toSignal(this.route.queryParamMap, { requireSync: true });
  /** The season shown: that of the URL, else where the viewer has got to. */
  protected readonly season = computed(() => {
    const data = this.data.value();
    if (!data?.seasons.length) {
      return undefined;
    }
    const asked = this.params().get('season');
    const numbered = (n: number | string | null | undefined) =>
      data.seasons.find((s) => String(s.seasonNumber) === String(n));
    const next = data.show.userState?.nextUpEpisodeId
      ? data.show.userState.nextUpSeasonNumber
      : undefined;
    return (
      numbered(asked) ??
      numbered(next) ??
      data.seasons.find((s) => s.seasonNumber > 0) ??
      data.seasons[0]
    );
  });
  private readonly seasonNumber = computed(() => this.season()?.seasonNumber);

  protected readonly facts = computed(() => {
    const show = this.data.value()?.show;
    if (!show) {
      return [];
    }
    const first = show.firstAirDate?.year;
    const last = show.status === TvShow_Status.ENDED ? show.lastAirDate?.year : undefined;
    const years = first ? (last && last !== first ? `${first}–${last}` : String(first)) : '';
    const status = TvShow_Status[show.status] ?? '';
    return [
      years,
      show.status ? status.charAt(0) + status.slice(1).toLowerCase().replace('_', ' ') : '',
      show.contentRating,
      `${show.seasonCount} ${show.seasonCount === 1 ? 'season' : 'seasons'}`,
      `${show.episodeCount} ${show.episodeCount === 1 ? 'episode' : 'episodes'}`,
    ].filter(Boolean);
  });

  protected readonly links = computed<LinkedText[]>(() => {
    const show = this.data.value()?.show;
    return [
      ...(show?.genres ?? []).map((genre) => ({ text: genre, link: ['/tv'], query: { genre } })),
      ...(show?.networks ?? []).map((network) => ({
        text: network,
        link: ['/tv'],
        query: { network },
      })),
    ];
  });

  protected readonly menu = computed(() => {
    const actions: MenuAction[] = [];
    if (this.may.edit()) {
      actions.push(
        { id: 'edit', label: 'Edit metadata' },
        { id: 'artwork', label: 'Choose artwork' },
        {
          id: 'refresh',
          label: 'Refresh metadata',
          disabled: this.data.value()?.show.metadataLocked,
        },
      );
    }
    if (this.may.remove()) {
      actions.push({ id: 'delete', label: 'Delete', danger: true });
    }
    return actions;
  });

  protected readonly seasonMenu = computed(() => [
    ...(this.may.edit()
      ? [
          { id: 'edit', label: 'Edit season' },
          { id: 'artwork', label: 'Choose season artwork' },
        ]
      : []),
    ...(this.may.transcode() ? [{ id: 'markers', label: 'Detect intros and credits' }] : []),
  ]);

  constructor() {
    const live = inject(LiveCatalog);
    effect(() => {
      this.show();
      untracked(() => {
        this.data.clear();
        this.episodes.clear();
        void this.load();
      });
    });
    effect(() => {
      const season = this.seasonNumber();
      untracked(() => {
        this.episodes.clear();
        if (season !== undefined) {
          void this.loadEpisodes();
        }
      });
    });
    follow(
      () => ['catalog/tvShows', ...live.watchStates()],
      () => void this.reload(),
      (e) => e.resourceType !== 'TvShow' || e.resourceId === this.show(),
    );
  }

  private async load(): Promise<void> {
    const id = this.show();
    await this.data.load(async () => {
      const [show, { seasons }] = await Promise.all([
        this.api.get(TvShowSchema, url`/v1/tvShows/${id}`),
        this.api.get(ListSeasonsResponseSchema, url`/v1/tvShows/${id}/seasons`, {
          query: { pageSize: 200, view: 'FULL' },
        }),
      ]);
      return { show, seasons };
    });
    const show = this.data.value()?.show;
    if (show) {
      this.title.setTitle(`${show.title} · Fractal`);
    }
  }

  private async loadEpisodes(): Promise<void> {
    const show = this.show();
    const season = this.seasonNumber();
    if (season === undefined) {
      return;
    }
    await this.episodes.load(async () => {
      const episodes: Episode[] = [];
      let pageToken = '';
      for (let page = 0; page < EPISODE_PAGES; page++) {
        const response = await this.api.get(
          ListEpisodesResponseSchema,
          url`/v1/tvShows/${show}/seasons/${season}/episodes`,
          { query: { pageSize: 200, pageToken } },
        );
        episodes.push(...response.episodes);
        pageToken = response.nextPageToken;
        if (!pageToken) {
          break;
        }
      }
      return episodes;
    });
  }

  private async reload(): Promise<void> {
    await this.load();
    await this.loadEpisodes();
  }

  protected playbackState(episode: Episode): string {
    return PLAYBACK[episode.playback?.state ?? 0];
  }

  protected chooseSeason(number: number): void {
    void this.router.navigate([], {
      relativeTo: this.route,
      queryParams: { season: number },
      replaceUrl: true,
    });
  }

  protected seasonName(season: Season): string {
    return season.title || (season.seasonNumber ? `Season ${season.seasonNumber}` : 'Specials');
  }

  protected async favorite(on: boolean): Promise<void> {
    if (await this.actions.favorite('tvShowId', this.show(), on)) {
      await this.load();
    }
  }

  protected async playedShow(on: boolean): Promise<void> {
    if (await this.actions.playedAll(this.show(), undefined, on)) {
      await this.reload();
    }
  }

  protected async playedSeason(season: Season, on: boolean): Promise<void> {
    if (await this.actions.playedAll(this.show(), season.seasonNumber, on)) {
      await this.reload();
    }
  }

  protected async playedEpisode(episode: Episode): Promise<void> {
    if (await this.actions.played(episode.id, !episode.userState?.played)) {
      await this.reload();
    }
  }

  protected transcodeIt(season?: Season): void {
    const title = this.data.value()!.show.title;
    const path = season
      ? url`/v1/tvShows/${this.show()}/seasons/${season.seasonNumber}`
      : url`/v1/tvShows/${this.show()}`;
    const run = async (choice: TranscodeChoice) => {
      const action = `${path}:transcode`;
      const { jobsCreated } = season
        ? await this.api.post(TranscodeFanOutResponseSchema, action, {
            schema: TranscodeSeasonRequestSchema,
            value: choice,
          })
        : await this.api.post(TranscodeFanOutResponseSchema, action, {
            schema: TranscodeTvShowRequestSchema,
            value: choice,
          });
      return jobsCreated
        ? `Queued ${jobsCreated} ${jobsCreated === 1 ? 'episode' : 'episodes'} for transcoding.`
        : 'There was nothing to queue.';
    };
    this.dialogs
      .open<string, TranscodeRequest>(TranscodeDialog, {
        title: `Transcode ${season ? `${title}, ${this.seasonName(season)}` : title}`,
        many: true,
        run,
      })
      .closed.subscribe((said) => {
        if (said) {
          this.toasts.show(said, 'success');
        }
      });
  }

  protected async choose(action: string): Promise<void> {
    const show = this.data.value()!.show;
    const path = url`/v1/tvShows/${show.id}`;
    switch (action) {
      case 'edit':
        this.edit(show);
        break;
      case 'artwork':
        this.artwork(show);
        break;
      case 'refresh':
        if (await this.actions.refresh(path)) {
          await this.reload();
        }
        break;
      case 'delete':
        if (await this.actions.delete(path, show.etag, show.title)) {
          await this.router.navigateByUrl('/tv');
        }
        break;
    }
  }

  protected chooseForSeason(season: Season, action: string): void {
    if (action === 'edit') {
      this.editSeason(season);
    } else if (action === 'markers') {
      void this.detectMarkers(season);
    } else {
      this.seasonArtwork(season);
    }
  }

  private async detectMarkers(season: Season): Promise<void> {
    try {
      const { jobsCreated } = await this.api.post(
        TranscodeFanOutResponseSchema,
        `${url`/v1/tvShows/${this.show()}/seasons/${season.seasonNumber}`}:detectMarkers`,
        { schema: DetectSeasonMarkersRequestSchema, value: {} },
      );
      this.toasts.show(
        `Queued marker detection for ${jobsCreated} ${jobsCreated === 1 ? 'episode' : 'episodes'}.`,
        'success',
      );
    } catch (error) {
      this.toasts.show(errorMessage(error), 'error');
    }
  }

  private edit(show: TvShow): void {
    const request: EditRequest = {
      title: 'Edit metadata',
      locked: show.metadataLocked,
      fields: [
        field('title', 'Title', show.title),
        field('sortTitle', 'Sort title', show.sortTitle),
        field('overview', 'Overview', show.overview, 'textarea'),
        field('firstAirDate', 'First aired', dateValue(show.firstAirDate), 'date'),
        field('lastAirDate', 'Last aired', dateValue(show.lastAirDate), 'date'),
        field('genres', 'Genres', show.genres.join(', '), 'list'),
        field('networks', 'Networks', show.networks.join(', '), 'list'),
        field('contentRating', 'Content rating', show.contentRating),
        field('tmdbId', 'TMDB ID', show.tmdbId ? String(show.tmdbId) : '', 'number'),
        field('tvdbId', 'TVDB ID', show.tvdbId),
      ],
      save: async (changed, locked) => {
        const { value, mask } = update(changed, locked, {
          firstAirDate: parseDate,
          lastAirDate: parseDate,
          genres: parseList,
          networks: parseList,
          tmdbId: (v) => BigInt(wholeNumber(v)),
        });
        await this.api.patch(
          TvShowSchema,
          url`/v1/tvShows/${show.id}`,
          { ...value, etag: show.etag },
          mask,
        );
        await this.load();
      },
    };
    this.dialogs.open(EditDialog, request, '36rem');
  }

  private editSeason(season: Season): void {
    const request: EditRequest = {
      title: `Edit ${this.seasonName(season)}`,
      locked: season.metadataLocked,
      fields: [
        field('title', 'Title', season.title),
        field('overview', 'Overview', season.overview, 'textarea'),
        field('airDate', 'Air date', dateValue(season.airDate), 'date'),
        field('tmdbId', 'TMDB ID', season.tmdbId ? String(season.tmdbId) : '', 'number'),
      ],
      save: async (changed, locked) => {
        const { value, mask } = update(changed, locked, {
          airDate: parseDate,
          tmdbId: (v) => BigInt(wholeNumber(v)),
        });
        await this.api.patch(
          SeasonSchema,
          url`/v1/tvShows/${this.show()}/seasons/${season.seasonNumber}`,
          { ...value, etag: season.etag },
          mask,
        );
        await this.load();
      },
    };
    this.dialogs.open(EditDialog, request, '36rem');
  }

  private artwork(show: TvShow): void {
    const request: ArtworkRequest = {
      title: 'Choose artwork',
      types: [Image_Type.POSTER, Image_Type.BACKDROP, Image_Type.LOGO, Image_Type.BANNER],
      images: show.images ?? create(ImageSetSchema),
      set: async (type, source) => {
        await this.api.post(TvShowSchema, `${url`/v1/tvShows/${show.id}`}:setImage`, {
          schema: SetImageRequestSchema,
          value: { type, source },
        });
        await this.load();
        return this.data.value()?.show.images;
      },
    };
    this.dialogs.open(ArtworkDialog, request, '40rem');
  }

  private seasonArtwork(season: Season): void {
    const request: ArtworkRequest = {
      title: `Choose artwork for ${this.seasonName(season)}`,
      types: [Image_Type.POSTER, Image_Type.BACKDROP, Image_Type.BANNER],
      images: season.images ?? create(ImageSetSchema),
      set: async (type, source) => {
        const path = url`/v1/tvShows/${this.show()}/seasons/${season.seasonNumber}`;
        await this.api.post(SeasonSchema, `${path}:setImage`, {
          schema: SetImageRequestSchema,
          value: { type, source },
        });
        await this.load();
        const after = this.data
          .value()
          ?.seasons.find((s) => s.seasonNumber === season.seasonNumber);
        return after?.images;
      },
    };
    this.dialogs.open(ArtworkDialog, request, '40rem');
  }
}
