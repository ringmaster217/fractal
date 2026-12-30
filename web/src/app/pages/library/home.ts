import { Component, computed, DestroyRef, effect, inject, signal, untracked } from '@angular/core';
import { NgTemplateOutlet } from '@angular/common';
import { RouterLink } from '@angular/router';
import { fromJson } from '@bufbuild/protobuf';
import { ListEpisodesResponseSchema } from '@gen/fractal/v1/tv_pb';
import { TaskProgressPayloadSchema } from '@gen/fractal/v1/events_pb';
import { ListPlaybackSessionsResponseSchema } from '@gen/fractal/v1/playback_session_pb';
import { SettingsSchema } from '@gen/fractal/v1/settings_pb';
import {
  ListTranscodeJobsResponseSchema,
  type TranscodeJob,
  TranscodeJob_State,
} from '@gen/fractal/v1/transcode_job_pb';
import { Permission } from '@gen/fractal/v1/user_pb';
import { ListContinueWatchingResponseSchema } from '@gen/fractal/v1/watch_state_pb';

import { ApiClient } from '../../core/api/client';
import { errorMessage } from '../../core/api/errors';
import { Auth } from '../../core/auth/auth';
import { Events } from '../../core/events';
import { BackdropCard, PosterCard } from '../../shared/cards';
import { Progress } from '../../shared/progress';
import { StateTag } from '../../shared/state-tag';
import { Player } from '../../player/player';
import { Catalog } from './catalog';
import { throttle, watchStateOf } from './live';
import { moviePoster, type Poster, showPoster } from './models';
import { type Resume, resumeCard } from './resume';

const ROW = 16;
const JOBS = 8;
const AGAIN_AFTER_MS = 2000;

interface Tile {
  label: string;
  value: number | null;
  sub: string;
  link: string;
  accent?: boolean;
}

/** One part of the page, read by itself: it loads, fails and is empty alone. */
class Part<T> {
  readonly value = signal<T | null>(null);
  readonly error = signal('');

  constructor(private readonly read: () => Promise<T>) {}

  async load(): Promise<void> {
    try {
      this.value.set(await this.read());
      this.error.set('');
    } catch (error) {
      // What was read before stays.
      if (this.value() === null) {
        this.error.set(errorMessage(error));
      }
    }
  }
}

@Component({
  selector: 'app-home',
  imports: [BackdropCard, NgTemplateOutlet, PosterCard, Progress, RouterLink, StateTag],
  templateUrl: './home.html',
})
export class Home {
  protected readonly player = inject(Player);
  private readonly api = inject(ApiClient);
  private readonly catalog = inject(Catalog);
  private readonly auth = inject(Auth);

  protected readonly library = this.auth.can(Permission.LIBRARY_READ);
  protected readonly transcodes = this.auth.can(Permission.TRANSCODE_MANAGE);
  protected readonly manages = this.auth.can(Permission.SERVER_MANAGE);
  protected readonly stateNames = TranscodeJob_State;

  protected readonly continuing = new Part<Resume[]>(async () => {
    const response = await this.api.get(
      ListContinueWatchingResponseSchema,
      '/v1/users/me/continueWatching',
      { query: { pageSize: ROW } },
    );
    return response.items.map(resumeCard);
  });

  private readonly movies = new Part(async () => {
    const [recent, unwatched] = await Promise.all([
      this.catalog.movies({ orderBy: 'createTime desc', pageSize: ROW }),
      this.catalog.movies({ filter: 'userState.played = false', pageSize: 1 }),
    ]);
    return {
      recent: recent.items.map(moviePoster),
      total: recent.totalSize ?? 0,
      unwatched: unwatched.totalSize ?? 0,
    };
  });

  private readonly shows = new Part(async () => {
    const [recent, episodes] = await Promise.all([
      this.catalog.shows({ orderBy: 'createTime desc', pageSize: ROW }),
      this.api.get(ListEpisodesResponseSchema, '/v1/tvShows/-/seasons/-/episodes', {
        query: { pageSize: 1 },
      }),
    ]);
    return {
      recent: recent.items.map(showPoster),
      total: recent.totalSize ?? 0,
      episodes: episodes.totalSize ?? 0,
    };
  });

  private readonly streams = new Part(async () => {
    const [sessions, settings] = await Promise.all([
      this.api.get(ListPlaybackSessionsResponseSchema, '/v1/playbackSessions', {
        query: { pageSize: 1 },
      }),
      this.api.get(SettingsSchema, '/v1/settings'),
    ]);
    return {
      active: sessions.totalSize ?? 0,
      limit: settings.playback?.maxConcurrentStreamsPerUser ?? 0,
    };
  });

  protected readonly jobs = new Part(async () => {
    const list = (filter: string, pageSize: number) =>
      this.api.get(ListTranscodeJobsResponseSchema, '/v1/transcodeJobs', {
        query: { filter, pageSize },
      });
    const [running, queued] = await Promise.all([
      list('state = RUNNING', JOBS),
      list('state = QUEUED', JOBS),
    ]);
    return {
      list: [...running.transcodeJobs, ...queued.transcodeJobs].slice(0, JOBS),
      running: running.totalSize ?? 0,
      queued: queued.totalSize ?? 0,
    };
  });

  protected readonly recentMovies = computed<Poster[] | null>(
    () => this.movies.value()?.recent ?? null,
  );
  protected readonly recentShows = computed<Poster[] | null>(
    () => this.shows.value()?.recent ?? null,
  );
  protected readonly moviesError = this.movies.error;
  protected readonly showsError = this.shows.error;

  protected readonly tiles = computed<Tile[]>(() => {
    const tiles: Tile[] = [];
    if (this.library) {
      const movies = this.movies.value();
      const shows = this.shows.value();
      tiles.push(
        {
          label: 'Movies',
          value: movies?.total ?? null,
          sub: movies ? `${movies.unwatched} unwatched` : '',
          link: '/movies',
        },
        {
          label: 'TV Shows',
          value: shows?.total ?? null,
          sub: shows ? `${shows.episodes} ${shows.episodes === 1 ? 'episode' : 'episodes'}` : '',
          link: '/tv',
        },
      );
    }
    if (this.manages) {
      const streams = this.streams.value();
      tiles.push({
        label: 'Active Streams',
        value: streams?.active ?? null,
        sub: streams
          ? streams.limit
            ? `limit ${streams.limit} per user`
            : 'no limit per user'
          : '',
        link: '/admin/streams',
        accent: true,
      });
    }
    if (this.transcodes) {
      const jobs = this.jobs.value();
      tiles.push({
        label: 'Jobs Running',
        value: jobs?.running ?? null,
        sub: jobs ? `${jobs.queued} queued` : '',
        link: '/jobs',
        accent: true,
      });
    }
    return tiles;
  });

  constructor() {
    this.load();
    this.follow(inject(Events), inject(DestroyRef));
  }

  protected load(): void {
    if (this.library) {
      void this.continuing.load();
      void this.movies.load();
      void this.shows.load();
    }
    if (this.manages) {
      void this.streams.load();
    }
    if (this.transcodes) {
      void this.jobs.load();
    }
  }

  /** The line under a job's title. */
  protected work(job: TranscodeJob): string {
    const parts = [...job.profileIds];
    if (job.includeTranscription) {
      parts.push('transcription');
    }
    if (job.includeTrickplay) {
      parts.push('trickplay');
    }
    if (job.includeMarkerDetection) {
      parts.push('markers');
    }
    return [job.sourceSummary?.subtitle, parts.join(', ')].filter(Boolean).join(' · ');
  }

  private follow(events: Events, destroy: DestroyRef): void {
    const again = (part: Part<unknown>) =>
      throttle(() => void part.load(), AGAIN_AFTER_MS, destroy);
    const watch = (topics: string[], sink: Parameters<Events['watch']>[1]) =>
      destroy.onDestroy(events.watch(topics, sink));

    if (this.library) {
      const continuing = again(this.continuing);
      const movies = again(this.movies);
      const shows = again(this.shows);
      const all = () => {
        continuing();
        movies();
        shows();
      };
      watch(['catalog', `users/${this.auth.user()?.id}/watchStates`], {
        resync: all,
        event: (event) => {
          if (event.resourceType === 'WatchState') {
            continuing();
            // What has been watched shows on the posters and in the counts.
            if (watchStateOf(event)?.item.case === 'movieId') {
              movies();
            } else {
              shows();
            }
          } else if (event.resourceType === 'Movie') {
            movies();
          } else {
            shows();
          }
        },
      });
    }
    if (this.manages) {
      const streams = again(this.streams);
      watch(['playbackSessions'], {
        resync: streams,
        event: (e) => {
          if (e.type !== 'PLAYBACK_PROGRESS') {
            streams();
          }
        },
      });
    }
    if (this.transcodes) {
      const jobs = again(this.jobs);
      watch(['transcodeJobs'], { resync: jobs, event: jobs });
      this.followProgress(events, jobs);
    }
  }

  /** Progress comes on each running job's own topic. */
  private followProgress(events: Events, resync: () => void): void {
    const running = computed(() =>
      (this.jobs.value()?.list ?? [])
        .filter((job) => job.state === TranscodeJob_State.RUNNING)
        .map((job) => `transcodeJobs/${job.id}`)
        .join(' '),
    );
    effect((onCleanup) => {
      const topics = running();
      if (!topics) {
        return;
      }
      const stop = untracked(() =>
        events.watch(topics.split(' '), {
          resync,
          event: (event) => {
            if (event.type !== 'PROGRESS') {
              return;
            }
            const { jobId, jobProgressPercent } = fromJson(
              TaskProgressPayloadSchema,
              event.payload!,
              { ignoreUnknownFields: true },
            );
            this.jobs.value.update(
              (jobs) =>
                jobs && {
                  ...jobs,
                  list: jobs.list.map((job) =>
                    job.id === jobId ? { ...job, progressPercent: jobProgressPercent } : job,
                  ),
                },
            );
          },
        }),
      );
      onCleanup(stop);
    });
  }
}
