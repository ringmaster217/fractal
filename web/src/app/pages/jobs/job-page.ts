import { DatePipe } from '@angular/common';
import { Component, computed, effect, inject, input, untracked } from '@angular/core';
import { Router, RouterLink } from '@angular/router';
import { timestampDate } from '@bufbuild/protobuf/wkt';
import {
  type TranscodeJob,
  TranscodeJob_State as State,
  TranscodeJobSchema,
} from '@gen/fractal/v1/transcode_job_pb';
import { Permission } from '@gen/fractal/v1/user_pb';

import { ApiClient, url } from '../../core/api/client';
import { Auth } from '../../core/auth/auth';
import { formatBytes, formatDuration, seconds } from '../../shared/format';
import { Progress } from '../../shared/progress';
import { StateTag } from '../../shared/state-tag';
import { Loaded } from '../detail/resource';
import {
  itemLink,
  JobActions,
  jobFrom,
  jobTitle,
  Tasks,
  unfinished,
  watchTopics,
  WorkerNames,
} from './job-data';
import { TaskTable } from './task-table';

const PRIORITIES = [
  { value: 10, label: 'High' },
  { value: 0, label: 'Normal' },
  { value: -10, label: 'Low' },
];

/** One transcode job and its tasks. */
@Component({
  selector: 'app-job-page',
  imports: [DatePipe, Progress, RouterLink, StateTag, TaskTable],
  templateUrl: './job-page.html',
})
export class JobPage {
  private readonly api = inject(ApiClient);
  private readonly router = inject(Router);
  protected readonly managesWorkers = inject(Auth).can(Permission.SERVER_MANAGE);
  protected readonly actions = new JobActions();
  protected readonly workers = new WorkerNames();
  protected readonly tasks = new Tasks();
  protected readonly data = new Loaded<TranscodeJob>();

  /** From the route. */
  readonly job = input.required<string>();

  protected readonly State = State;
  protected readonly title = jobTitle;
  protected readonly link = itemLink;
  protected readonly bytes = formatBytes;

  protected readonly unfinished = computed(() => unfinished(this.data.value()!));

  /** The named priorities, and the job's own if it has another. */
  protected readonly priorities = computed(() => {
    const own = this.data.value()!.priority;
    return PRIORITIES.some((p) => p.value === own)
      ? PRIORITIES
      : [...PRIORITIES, { value: own, label: String(own) }];
  });

  protected readonly times = computed(() => {
    const job = this.data.value()!;
    return [
      { label: 'Created', at: job.createTime },
      { label: 'Started', at: job.startTime },
      { label: 'Ended', at: job.endTime },
    ].flatMap(({ label, at }) => (at ? [{ label, at: timestampDate(at) }] : []));
  });

  constructor() {
    watchTopics(() => [`transcodeJobs/${this.job()}`], {
      resync: () => void this.load(),
      event: (event) => {
        const job = this.data.value();
        if (event.type === 'RESOURCE_DELETED' && event.resourceId === this.job()) {
          void this.router.navigateByUrl('/jobs/history');
          return;
        }
        this.tasks.apply(event);
        if (job) {
          this.data.value.set(jobFrom(event, job));
        }
      },
    });
    effect(() => {
      this.job();
      untracked(() => {
        this.data.clear();
        this.tasks.list.set(null);
        void this.load();
      });
    });
  }

  private load(): Promise<unknown> {
    const id = this.job();
    return Promise.all([
      this.data.load(
        () => this.api.get(TranscodeJobSchema, url`/v1/transcodeJobs/${id}`),
        'There is no such job. It may have been deleted.',
      ),
      this.tasks.load(id),
    ]);
  }

  protected state(job: TranscodeJob): string {
    return State[job.state];
  }

  protected ran(job: TranscodeJob): string {
    const { startTime, endTime } = job;
    return startTime && endTime ? formatDuration(seconds(endTime) - seconds(startTime)) : '';
  }

  protected async prioritise(job: TranscodeJob, priority: number): Promise<void> {
    await this.actions.setPriority(job, priority);
    await this.load();
  }

  protected async act(job: TranscodeJob, action: 'cancel' | 'retry' | 'remove'): Promise<void> {
    if (!(await this.actions[action](job))) {
      return;
    }
    if (action === 'remove') {
      await this.router.navigateByUrl('/jobs/history');
    } else {
      await this.load();
    }
  }
}
