import { computed, effect, inject, Injectable, signal, untracked } from '@angular/core';
import { timestampDate } from '@bufbuild/protobuf/wkt';
import {
  type Library,
  LibrarySchema,
  ListLibrariesResponseSchema,
} from '@gen/fractal/v1/library_pb';
import { SoftwareUpdate_State, SoftwareUpdateSchema } from '@gen/fractal/v1/software_update_pb';
import {
  ListTranscodeJobsResponseSchema,
  type TranscodeJob,
  TranscodeJob_State,
  TranscodeJobSchema,
} from '@gen/fractal/v1/transcode_job_pb';
import { Permission } from '@gen/fractal/v1/user_pb';
import {
  ListWorkersResponseSchema,
  type Worker,
  Worker_State,
  WorkerSchema,
} from '@gen/fractal/v1/worker_pb';

import { ApiClient } from '../core/api/client';
import { decode } from '../core/api/decode';
import { Auth } from '../core/auth/auth';
import { Events, type ServerEvent } from '../core/events';
import { BLOCKERS } from '../pages/admin/software-update-text';
import { jobTitle } from '../pages/jobs/job-data';

export interface Notice {
  /** What it is about, so that it is told of once. */
  id: string;
  title: string;
  detail: string;
  link: string[];
  at: Date;
}

const KEPT = 50;
/** No event tells of a new version, so it is asked for. */
const UPDATE_EVERY_MS = 3_600_000;

/**
 * What has gone wrong while the app has been open: failed jobs, failed scans
 * and workers gone offline; and a new version of the server that waits for
 * someone. The server stores no notifications, so these last as long as the
 * page does.
 */
@Injectable({ providedIn: 'root' })
export class Notices {
  private readonly api = inject(ApiClient);
  private readonly auth = inject(Auth);
  private readonly events = inject(Events);

  readonly list = signal<Notice[]>([]);
  readonly unread = signal(0);
  /** Whether there is anything this user could be told of. */
  readonly possible = computed(
    () => this.auth.can(Permission.TRANSCODE_MANAGE) || this.auth.can(Permission.SERVER_MANAGE),
  );

  /** When the watching began: what failed before then is not news. */
  private since = new Date();
  private readonly seen = new Set<string>();
  private readonly offline = new Set<string>();

  constructor() {
    const who = computed(() => this.auth.user()?.id);
    effect((onCleanup) => {
      const user = who();
      const jobs = this.auth.can(Permission.TRANSCODE_MANAGE);
      const server = this.auth.can(Permission.SERVER_MANAGE);
      untracked(() => {
        this.forget();
        if (!user) {
          return;
        }
        const stops: (() => void)[] = [];
        if (jobs) {
          stops.push(
            this.events.watch(['transcodeJobs'], {
              resync: () => void this.readJobs(),
              event: (e) => this.jobEvent(e),
            }),
          );
        }
        if (server) {
          stops.push(
            this.events.watch(['libraries'], {
              resync: () => void this.readLibraries(),
              event: (e) => this.libraryEvent(e),
            }),
            this.events.watch(['workers'], {
              resync: () => void this.readWorkers(),
              event: (e) => this.workerEvent(e),
            }),
          );
          // One already offline is seen as much as one that goes.
          void this.readWorkers();
          void this.readUpdate();
          const timer = setInterval(() => void this.readUpdate(), UPDATE_EVERY_MS);
          stops.push(() => clearInterval(timer));
        }
        onCleanup(() => stops.forEach((stop) => stop()));
      });
    });
  }

  read(): void {
    this.unread.set(0);
  }

  clear(): void {
    this.list.set([]);
    this.unread.set(0);
  }

  private forget(): void {
    this.clear();
    this.seen.clear();
    this.offline.clear();
    this.since = new Date();
  }

  private add(notice: Notice): void {
    if (this.seen.has(notice.id)) {
      return;
    }
    this.seen.add(notice.id);
    this.list.update((list) => [notice, ...list].slice(0, KEPT));
    this.unread.update((n) => Math.min(n + 1, KEPT));
  }

  private jobEvent(event: ServerEvent): void {
    if (event.resourceType === 'TranscodeJob' && event.type !== 'RESOURCE_DELETED') {
      if (event.payload && event.type !== 'PROGRESS') {
        this.job(decode(TranscodeJobSchema, event.payload));
      }
    }
  }

  private job(job: TranscodeJob): void {
    const ended = job.endTime ? timestampDate(job.endTime) : new Date();
    if (job.state !== TranscodeJob_State.FAILED || ended < this.since) {
      return;
    }
    this.add({
      id: `job/${job.id}/${ended.getTime()}`,
      title: `A job failed: ${jobTitle(job)}`,
      detail: job.error?.message ?? '',
      link: ['/jobs', job.id],
      at: ended,
    });
  }

  private libraryEvent(event: ServerEvent): void {
    if (event.resourceType === 'Library' && event.type === 'RESOURCE_UPDATED' && event.payload) {
      this.library(decode(LibrarySchema, event.payload));
    }
  }

  private library(library: Library): void {
    const at = library.lastScanTime ? timestampDate(library.lastScanTime) : new Date();
    if (!library.lastScanError || at < this.since) {
      return;
    }
    this.add({
      id: `scan/${library.id}/${at.getTime()}`,
      title: `A scan failed: ${library.displayName}`,
      detail: library.lastScanError.message,
      link: ['/admin/libraries'],
      at,
    });
  }

  private workerEvent(event: ServerEvent): void {
    if (event.resourceType !== 'Worker') {
      return;
    }
    if (event.type === 'RESOURCE_DELETED') {
      this.offline.delete(event.resourceId!);
    } else if (event.payload) {
      this.worker(decode(WorkerSchema, event.payload));
    }
  }

  private worker(worker: Worker): void {
    if (worker.state !== Worker_State.OFFLINE) {
      this.offline.delete(worker.id);
      return;
    }
    if (this.offline.has(worker.id)) {
      return;
    }
    this.offline.add(worker.id);
    const at = new Date();
    this.add({
      // Told of again should it come back and go again.
      id: `worker/${worker.id}/${at.getTime()}`,
      title: `A worker is offline: ${worker.displayName || worker.id}`,
      detail: '',
      link: ['/jobs/workers', worker.id],
      at,
    });
  }

  private async readJobs(): Promise<void> {
    try {
      const { transcodeJobs } = await this.api.get(
        ListTranscodeJobsResponseSchema,
        '/v1/transcodeJobs',
        { query: { filter: 'state = FAILED', orderBy: 'createTime desc', pageSize: KEPT } },
      );
      transcodeJobs.forEach((job) => this.job(job));
    } catch {
      // The next event or reconnection tells.
    }
  }

  private async readLibraries(): Promise<void> {
    try {
      const { libraries } = await this.api.get(ListLibrariesResponseSchema, '/v1/libraries', {
        query: { pageSize: 200 },
      });
      libraries.forEach((library) => this.library(library));
    } catch {
      // As above.
    }
  }

  private async readUpdate(): Promise<void> {
    try {
      const update = await this.api.get(SoftwareUpdateSchema, '/v1/softwareUpdate');
      // One being installed needs nobody.
      if (update.state === SoftwareUpdate_State.AVAILABLE) {
        this.add({
          id: `update/${update.latestVersion}`,
          title: `Fractal ${update.latestVersion} is available`,
          detail: update.error?.message ?? BLOCKERS[update.blocker],
          link: ['/admin/settings'],
          at: new Date(),
        });
      }
    } catch {
      // The next time tells.
    }
  }

  private async readWorkers(): Promise<void> {
    try {
      const { workers } = await this.api.get(ListWorkersResponseSchema, '/v1/workers', {
        query: { pageSize: 200 },
      });
      workers.forEach((worker) => this.worker(worker));
    } catch {
      // As above.
    }
  }
}
