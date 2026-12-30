import { DialogRef } from '@angular/cdk/dialog';
import { Component, computed, DestroyRef, inject, signal, viewChild } from '@angular/core';
import {
  type Library,
  Library_ContentType,
  ListLibrariesResponseSchema,
} from '@gen/fractal/v1/library_pb';
import type { Movie } from '@gen/fractal/v1/movie_pb';
import { ListSeasonsResponseSchema, type Season, type TvShow } from '@gen/fractal/v1/tv_pb';
import {
  SearchResponseSchema,
  SearchResult_ResultType as ResultType,
} from '@gen/fractal/v1/search_pb';
import {
  TranscodeFanOutResponseSchema,
  TranscodeItemRequestSchema,
  type TranscodeJob,
  TranscodeJobSchema,
  TranscodeMoviesRequestSchema,
  TranscodeTvShowRequestSchema,
} from '@gen/fractal/v1/transcode_job_pb';

import { ApiClient, url } from '../../core/api/client';
import { errorMessage } from '../../core/api/errors';
import { DialogFrame } from '../../shared/dialog';
import { formatBytes } from '../../shared/format';
import { TranscodeOptions } from './transcode-options';

type Kind = 'movie' | 'movies' | 'show';

interface Match {
  id: string;
  title: string;
  detail: string;
}

interface Preview {
  text: string;
  /** Nothing would be queued. */
  empty: boolean;
}

const SEARCH_AFTER_MS = 200;
const PREVIEW_AFTER_MS = 200;

/** Queues transcoding for movies, a show or some of its seasons. */
@Component({
  selector: 'app-new-job-dialog',
  imports: [DialogFrame, TranscodeOptions],
  templateUrl: './new-job-dialog.html',
})
export class NewJobDialog {
  private readonly api = inject(ApiClient);
  protected readonly ref = inject<DialogRef<string>>(DialogRef);
  private readonly options = viewChild.required(TranscodeOptions);

  protected readonly kinds: { id: Kind; label: string }[] = [
    { id: 'movie', label: 'A movie' },
    { id: 'movies', label: 'All movies' },
    { id: 'show', label: 'A show' },
  ];
  protected readonly kind = signal<Kind>('movie');
  protected readonly matches = signal<Match[] | null>(null);
  protected readonly picked = signal<Match | null>(null);
  protected readonly libraries = signal<Library[]>([]);
  private readonly library = signal('');
  protected readonly seasons = signal<Season[]>([]);
  /** The season numbers chosen; none is all of them. */
  protected readonly chosenSeasons = signal<number[]>([]);

  protected readonly preview = signal<Preview | null>(null);
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly ready = computed(() => this.kind() === 'movies' || this.picked() !== null);

  private searchTimer?: ReturnType<typeof setTimeout>;
  private previewTimer?: ReturnType<typeof setTimeout>;
  private searched = 0;
  private previewed = 0;

  constructor() {
    inject(DestroyRef).onDestroy(() => {
      clearTimeout(this.searchTimer);
      clearTimeout(this.previewTimer);
    });
    void this.api
      .get(ListLibrariesResponseSchema, '/v1/libraries', { query: { pageSize: 100 } })
      .then((r) =>
        this.libraries.set(r.libraries.filter((l) => l.contentType === Library_ContentType.MOVIES)),
      )
      .catch(() => undefined);
  }

  protected choose(kind: Kind): void {
    this.kind.set(kind);
    this.matches.set(null);
    this.picked.set(null);
    this.seasons.set([]);
    this.chosenSeasons.set([]);
    this.searched++;
    clearTimeout(this.searchTimer);
    this.review();
  }

  protected search(text: string): void {
    clearTimeout(this.searchTimer);
    const searched = ++this.searched;
    if (!text.trim()) {
      this.matches.set(null);
      return;
    }
    this.searchTimer = setTimeout(() => void this.find(text.trim(), searched), SEARCH_AFTER_MS);
  }

  private async find(text: string, searched: number): Promise<void> {
    const type = this.kind() === 'show' ? ResultType.TV_SHOW : ResultType.MOVIE;
    try {
      const { results } = await this.api.get(SearchResponseSchema, '/v1:search', {
        query: { query: text, types: ResultType[type], pageSize: 10 },
      });
      if (searched !== this.searched) {
        return;
      }
      this.matches.set(
        results.flatMap((r) =>
          r.resource.case === 'movie' || r.resource.case === 'tvShow'
            ? [match(r.resource.value)]
            : [],
        ),
      );
      this.error.set('');
    } catch (error) {
      if (searched === this.searched) {
        this.error.set(errorMessage(error));
      }
    }
  }

  protected async pick(found: Match): Promise<void> {
    this.picked.set(found);
    this.matches.set(null);
    this.review();
    if (this.kind() !== 'show') {
      return;
    }
    try {
      const { seasons } = await this.api.get(
        ListSeasonsResponseSchema,
        url`/v1/tvShows/${found.id}/seasons`,
        { query: { pageSize: 200 } },
      );
      if (this.picked() === found) {
        this.seasons.set(seasons);
      }
    } catch (error) {
      this.error.set(errorMessage(error));
    }
  }

  protected unpick(): void {
    this.picked.set(null);
    this.seasons.set([]);
    this.chosenSeasons.set([]);
    this.review();
  }

  protected within(library: string): void {
    this.library.set(library);
    this.review();
  }

  protected season(number: number, on: boolean): void {
    this.chosenSeasons.update((n) => (on ? [...n, number] : n.filter((other) => other !== number)));
    this.review();
  }

  /** Asks the server what queuing would do, once the choosing pauses. */
  protected review(): void {
    clearTimeout(this.previewTimer);
    const previewed = ++this.previewed;
    this.preview.set(null);
    this.error.set('');
    this.previewTimer = setTimeout(() => {
      if (!this.ready() || this.options().incomplete()) {
        return;
      }
      void this.send(true)
        .then((preview) => previewed === this.previewed && this.preview.set(preview))
        .catch((error: unknown) => {
          if (previewed === this.previewed) {
            this.preview.set({ text: errorMessage(error), empty: true });
          }
        });
    }, PREVIEW_AFTER_MS);
  }

  private async send(validateOnly: boolean): Promise<Preview> {
    const choice = { ...this.options().choice(), validateOnly };
    const { skipExisting, ...one } = choice;
    if (this.kind() === 'movie') {
      const job = await this.api.post(
        TranscodeJobSchema,
        url`/v1/movies/${this.picked()!.id}:transcode`,
        { schema: TranscodeItemRequestSchema, value: one },
      );
      return oneJob(job, validateOnly);
    }
    const library = this.library();
    const fanOut =
      this.kind() === 'movies'
        ? await this.api.post(TranscodeFanOutResponseSchema, '/v1/movies:transcode', {
            schema: TranscodeMoviesRequestSchema,
            value: { ...choice, filter: library ? `libraryId = "${library}"` : '' },
          })
        : await this.api.post(
            TranscodeFanOutResponseSchema,
            url`/v1/tvShows/${this.picked()!.id}:transcode`,
            {
              schema: TranscodeTvShowRequestSchema,
              value: { ...choice, skipExisting, seasonNumbers: this.chosenSeasons() },
            },
          );
    const count = fanOut.jobsCreated;
    const noun = this.kind() === 'movies' ? 'movie' : 'episode';
    const things = `${count} ${noun}${count === 1 ? '' : 's'}`;
    if (!validateOnly) {
      return {
        text: count ? `Queued ${things} for transcoding.` : 'There was nothing to queue.',
        empty: !count,
      };
    }
    return {
      // The estimate is only of the jobs that came back.
      text: count
        ? `${things} would be queued${size(fanOut.transcodeJobs, count)}.`
        : 'There is nothing to queue.',
      empty: !count,
    };
  }

  protected async queue(event: Event): Promise<void> {
    event.preventDefault();
    this.busy.set(true);
    this.error.set('');
    try {
      this.ref.close((await this.send(false)).text);
    } catch (error) {
      this.error.set(errorMessage(error));
    } finally {
      this.busy.set(false);
    }
  }
}

function match(item: Movie | TvShow): Match {
  const date = 'releaseDate' in item ? item.releaseDate : (item as TvShow).firstAirDate;
  return { id: item.id, title: item.title, detail: date?.year ? String(date.year) : '' };
}

function size(jobs: TranscodeJob[], count: number): string {
  const bytes = jobs.reduce((sum, job) => sum + Number(job.estimatedOutputBytes), 0);
  return bytes && jobs.length === count ? `, about ${formatBytes(bytes)} in all` : '';
}

function oneJob(job: TranscodeJob, validateOnly: boolean): Preview {
  if (!validateOnly) {
    return { text: 'Queued for transcoding.', empty: false };
  }
  const tasks = job.taskCount - job.skippedTaskCount;
  const skipped = job.skippedTaskCount ? `, and ${job.skippedTaskCount} skipped` : '';
  const bytes = Number(job.estimatedOutputBytes);
  const about = bytes ? `, about ${formatBytes(bytes)}` : '';
  return {
    text: `${tasks} ${tasks === 1 ? 'task' : 'tasks'} would be queued${skipped}${about}.`,
    empty: false,
  };
}
