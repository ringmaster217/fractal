import { DatePipe } from '@angular/common';
import {
  Component,
  computed,
  DestroyRef,
  effect,
  inject,
  Injector,
  input,
  runInInjectionContext,
  signal,
  untracked,
} from '@angular/core';
import { RouterLink } from '@angular/router';
import { fromJson } from '@bufbuild/protobuf';
import { timestampDate } from '@bufbuild/protobuf/wkt';
import {
  ListTranscodeJobsResponseSchema,
  type TranscodeJob,
  TranscodeJob_State as State,
  TranscodeJobSchema,
} from '@gen/fractal/v1/transcode_job_pb';

import { ApiClient } from '../../core/api/client';
import { PagedList } from '../../core/paged-list';
import { Dialogs } from '../../shared/dialog';
import { relativeTime } from '../../shared/format';
import { Icon } from '../../shared/icon';
import { Actions, type MenuAction } from '../../shared/menu';
import { Progress } from '../../shared/progress';
import { StateTag } from '../../shared/state-tag';
import { Toasts } from '../../shared/toasts';
import { throttle } from '../library/live';
import {
  JobActions,
  jobFrom,
  jobTitle,
  Tasks,
  unfinished,
  watchTopics,
  WorkerNames,
} from './job-data';
import { NewJobDialog } from './new-job-dialog';
import { PurgeDialog, type PurgeRequest } from './purge-dialog';
import { TaskTable } from './task-table';

export type JobsView = 'active' | 'queued' | 'history' | 'failed';

const PAGE_SIZE = 50;
const REFRESH_AFTER_MS = 500;

const VIEWS: Record<
  JobsView,
  { title: string; states: State[]; orderBy: string; empty: string; finished?: boolean }
> = {
  active: {
    title: 'Active jobs',
    states: [State.RUNNING],
    orderBy: 'createTime',
    empty: 'Nothing is being transcoded.',
  },
  queued: {
    title: 'Queued jobs',
    states: [State.QUEUED],
    orderBy: 'priority desc,createTime',
    empty: 'Nothing is waiting.',
  },
  history: {
    title: 'Job history',
    states: [State.SUCCEEDED, State.FAILED, State.CANCELLED],
    orderBy: 'endTime desc',
    empty: 'No job has finished yet.',
    finished: true,
  },
  failed: {
    title: 'Failed jobs',
    states: [State.FAILED],
    orderBy: 'endTime desc',
    empty: 'No job has failed.',
    finished: true,
  },
};

/** A list of transcode jobs, each of which opens to its tasks. */
@Component({
  selector: 'app-jobs',
  imports: [Actions, DatePipe, Icon, Progress, RouterLink, StateTag, TaskTable],
  templateUrl: './jobs.html',
})
export class Jobs {
  private readonly api = inject(ApiClient);
  private readonly dialogs = inject(Dialogs);
  private readonly toasts = inject(Toasts);
  private readonly injector = inject(Injector);
  protected readonly actions = new JobActions();
  protected readonly workers = new WorkerNames();

  /** From the route. */
  readonly view = input.required<JobsView>();
  protected readonly config = computed(() => VIEWS[this.view()]);

  protected readonly list = signal(new PagedList<TranscodeJob>(() => Promise.reject()));
  /** The jobs opened, with their tasks. */
  protected readonly open = signal(new Map<string, Tasks>());

  protected readonly title = jobTitle;

  constructor() {
    const refresh = throttle(
      () => void this.list().refresh(),
      REFRESH_AFTER_MS,
      inject(DestroyRef),
    );
    watchTopics(
      () => [
        'transcodeJobs',
        // Progress is told on each job's own topic.
        ...this.list()
          .items()
          .filter((job) => job.state === State.RUNNING || this.open().has(job.id))
          .map((job) => `transcodeJobs/${job.id}`),
      ],
      {
        resync: () => {
          refresh();
          for (const [id, tasks] of this.open()) {
            void tasks.load(id);
          }
        },
        event: (event) => {
          if (event.resourceType === 'TranscodeJob' && event.type !== 'PROGRESS') {
            const id = event.resourceId!;
            if (event.type === 'RESOURCE_DELETED') {
              this.list().remove(id);
              return;
            }
            const job = fromJson(TranscodeJobSchema, event.payload!, { ignoreUnknownFields: true });
            if (!this.config().states.includes(job.state)) {
              this.list().remove(id);
            } else if (
              this.list()
                .items()
                .some((have) => have.id === id)
            ) {
              this.list().replace(id, () => job);
            } else {
              refresh();
            }
            return;
          }
          const payload = event.payload as { jobId?: string } | undefined;
          const jobId = payload?.jobId;
          if (!jobId) {
            return;
          }
          this.open().get(jobId)?.apply(event);
          if (event.type === 'PROGRESS') {
            this.list().replace(jobId, (job) => jobFrom(event, job));
          }
        },
      },
    );
    effect(() => {
      const config = this.config();
      untracked(() => this.show(config));
    });
  }

  private show(config: (typeof VIEWS)[JobsView]): void {
    this.list().cancel();
    const filter = config.states.map((s) => `state = ${State[s]}`).join(' OR ');
    const list = new PagedList<TranscodeJob>(async (pageToken, signal) => {
      const response = await this.api.get(ListTranscodeJobsResponseSchema, '/v1/transcodeJobs', {
        query: { filter, orderBy: config.orderBy, pageSize: PAGE_SIZE, pageToken },
        signal,
      });
      return { ...response, items: response.transcodeJobs };
    });
    this.open.set(new Map());
    this.list.set(list);
    void list.more();
  }

  protected toggle(job: TranscodeJob): void {
    const open = new Map(this.open());
    if (!open.delete(job.id)) {
      const tasks = runInInjectionContext(this.injector, () => new Tasks());
      open.set(job.id, tasks);
      void tasks.load(job.id);
    }
    this.open.set(open);
  }

  protected state(job: TranscodeJob): string {
    return State[job.state];
  }

  protected counts(job: TranscodeJob): string {
    const wanted = job.taskCount - job.skippedTaskCount;
    const failed = job.failedTaskCount ? `, ${job.failedTaskCount} failed` : '';
    return `${job.succeededTaskCount} of ${wanted}${failed}`;
  }

  /** When it was made, or in the lists of the finished when it ended. */
  protected when(job: TranscodeJob): Date | null {
    const at = this.config().finished ? job.endTime : job.createTime;
    return at ? timestampDate(at) : null;
  }

  protected ago = relativeTime;

  protected offline(job: TranscodeJob): boolean {
    return !job.pinnedWorkerOnline && unfinished(job);
  }

  protected menu(job: TranscodeJob): MenuAction[] {
    return [
      ...(unfinished(job) ? [{ id: 'cancel', label: 'Cancel' }] : []),
      ...(job.state === State.FAILED || job.state === State.CANCELLED
        ? [{ id: 'retry', label: 'Retry' }]
        : []),
      { id: 'delete', label: 'Delete', danger: true },
    ];
  }

  protected async act(job: TranscodeJob, action: string): Promise<void> {
    const done = await (action === 'cancel'
      ? this.actions.cancel(job)
      : action === 'retry'
        ? this.actions.retry(job)
        : this.actions.remove(job));
    if (done) {
      void this.list().refresh();
    }
  }

  protected more(): void {
    void this.list().more();
  }

  protected newJob(): void {
    this.dialogs.open<string>(NewJobDialog, undefined, '34rem').closed.subscribe((said) => {
      if (said) {
        this.toasts.show(said, 'success');
        void this.list().refresh();
      }
    });
  }

  protected purge(): void {
    this.dialogs
      .open<string, PurgeRequest>(PurgeDialog, { states: this.config().states })
      .closed.subscribe((said) => {
        if (said) {
          this.toasts.show(said, 'success');
          void this.list().refresh();
        }
      });
  }
}
