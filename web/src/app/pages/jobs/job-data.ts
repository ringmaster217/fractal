import { DestroyRef, effect, inject, signal, untracked } from '@angular/core';
import { timestampDate } from '@bufbuild/protobuf/wkt';
import { TaskProgressPayloadSchema } from '@gen/fractal/v1/events_pb';
import {
  type TranscodeJob,
  TranscodeJob_State,
  TranscodeJobSchema,
} from '@gen/fractal/v1/transcode_job_pb';
import {
  ListTranscodeTasksResponseSchema,
  type TranscodeTask,
  TranscodeTask_State,
  TranscodeTask_Type,
  TranscodeTaskSchema,
} from '@gen/fractal/v1/transcode_task_pb';
import { Permission } from '@gen/fractal/v1/user_pb';
import { ListWorkersResponseSchema } from '@gen/fractal/v1/worker_pb';

import { decode } from '../../core/api/decode';
import { ApiClient, url } from '../../core/api/client';
import { errorMessage } from '../../core/api/errors';
import { Auth } from '../../core/auth/auth';
import { Events, type ServerEvent } from '../../core/events';
import { Dialogs } from '../../shared/dialog';
import { formatDuration, seconds } from '../../shared/format';
import { Toasts } from '../../shared/toasts';

/** Why a queued task is not running (spec section 9.6.1), in words. */
const REASONS: Record<string, string> = {
  NO_MATCHING_WORKER:
    'No connected worker can run this. Check that one is online with the encoder or capability it needs.',
  WORKERS_BUSY: 'Every worker that could run this is busy.',
  MODEL_UNAVAILABLE: 'No connected worker has the speech model this needs, or can download it.',
  STORAGE_UNAVAILABLE: 'Its storage location is disabled, unreachable or out of space.',
  WAITING_IN_QUEUE: 'Waiting its turn in the queue.',
};

const SKIPS: Record<string, string> = {
  SOURCE_SMALLER_THAN_PROFILE:
    'Skipped: the source is smaller, or has fewer channels, than the profile makes.',
  SOURCE_NOT_HDR: 'Skipped: the source is not HDR.',
  NO_VIDEO_STREAM: 'Skipped: the file has no picture.',
  SOURCE_TOO_LONG: 'Skipped: the source is too long for this.',
};

export const TASK_TYPES: Record<TranscodeTask_Type, string> = {
  [TranscodeTask_Type.TYPE_UNSPECIFIED]: 'Task',
  [TranscodeTask_Type.RENDITION]: 'Video',
  [TranscodeTask_Type.AUDIO_RENDITION]: 'Audio',
  [TranscodeTask_Type.TRANSCRIPTION]: 'Transcript',
  [TranscodeTask_Type.TRICKPLAY]: 'Seek previews',
  [TranscodeTask_Type.MARKER_DETECTION]: 'Markers',
};

export function taskName(task: TranscodeTask): string {
  const type = TASK_TYPES[task.type];
  const profile = task.profileDisplayName || task.profileId;
  if (!profile) {
    return type;
  }
  const stream = task.type === TranscodeTask_Type.AUDIO_RENDITION;
  return `${type}: ${profile}${stream ? ` (stream ${task.sourceAudioStreamIndex})` : ''}`;
}

/** What there is to say of a task besides its state. */
export function taskNote(task: TranscodeTask): { text: string; error: boolean } | null {
  if (task.state === TranscodeTask_State.QUEUED) {
    const reason = REASONS[task.schedulingReason] ?? task.schedulingReason;
    const last = task.error?.message;
    if (last) {
      return { text: `Last attempt failed: ${last}. ${reason}`, error: false };
    }
    return reason ? { text: reason, error: false } : null;
  }
  if (task.state === TranscodeTask_State.SKIPPED) {
    return { text: SKIPS[task.skipReason] ?? task.skipReason, error: false };
  }
  return task.state === TranscodeTask_State.FAILED && task.error
    ? { text: task.error.message, error: true }
    : null;
}

/** "1.8× · about 4m left", for a task that is running. */
export function taskPace(task: TranscodeTask, now = Date.now()): string {
  if (task.state !== TranscodeTask_State.RUNNING) {
    return '';
  }
  const p = task.progress;
  const parts: string[] = [];
  if (p?.speedFactor) {
    parts.push(`${p.speedFactor.toFixed(1)}×`);
  }
  if (p?.framesPerSecond) {
    parts.push(`${Math.round(p.framesPerSecond)} fps`);
  }
  let left = 0;
  if (p?.estimatedEndTime) {
    left = (timestampDate(p.estimatedEndTime).getTime() - now) / 1000;
  } else if (p?.speedFactor) {
    left = (seconds(p.totalDuration) - seconds(p.processedDuration)) / p.speedFactor;
  }
  if (left > 0) {
    parts.push(`about ${formatDuration(left)} left`);
  }
  return parts.join(' · ');
}

export function jobTitle(job: TranscodeJob): string {
  const summary = job.sourceSummary;
  const id = job.source.value ?? job.id;
  return [summary?.title || id, summary?.subtitle].filter((s) => s).join(' · ');
}

export function itemLink(job: TranscodeJob): string[] {
  return [job.source.case === 'episodeId' ? '/episodes' : '/movies', job.source.value ?? ''];
}

export const unfinished = (job: TranscodeJob) =>
  job.state === TranscodeJob_State.QUEUED || job.state === TranscodeJob_State.RUNNING;

/** The tasks of one job, kept up to date by what is heard of them. */
export class Tasks {
  private readonly api = inject(ApiClient);

  readonly list = signal<TranscodeTask[] | null>(null);
  readonly error = signal('');
  private asked = 0;

  async load(jobId: string): Promise<void> {
    const asked = ++this.asked;
    try {
      const { tasks } = await this.api.get(
        ListTranscodeTasksResponseSchema,
        url`/v1/transcodeJobs/${jobId}/tasks`,
        { query: { pageSize: 500 } },
      );
      if (asked === this.asked) {
        this.list.set(tasks);
        this.error.set('');
      }
    } catch (error) {
      if (asked === this.asked) {
        this.error.set(errorMessage(error));
      }
    }
  }

  /** Takes in an event about a task. */
  apply(event: ServerEvent): void {
    if (event.resourceType !== 'TranscodeTask' || !event.payload) {
      return;
    }
    if (event.type === 'PROGRESS') {
      const p = decode(TaskProgressPayloadSchema, event.payload);
      this.change(p.taskId, (task) => ({
        ...task,
        state: p.state,
        assignedWorkerId: p.workerId,
        progress: p.progress,
      }));
    } else {
      const next = decode(TranscodeTaskSchema, event.payload);
      this.change(next.id, () => next);
    }
  }

  private change(id: string, to: (task: TranscodeTask) => TranscodeTask): void {
    this.list.update((list) => list?.map((task) => (task.id === id ? to(task) : task)) ?? null);
  }
}

/** The job that progress says is further on, or the job an event carries. */
export function jobFrom(event: ServerEvent, have: TranscodeJob): TranscodeJob {
  if (event.type === 'PROGRESS' && event.payload) {
    const p = decode(TaskProgressPayloadSchema, event.payload);
    return p.jobId === have.id ? { ...have, progressPercent: p.jobProgressPercent } : have;
  }
  if (event.resourceType === 'TranscodeJob' && event.resourceId === have.id && event.payload) {
    return event.type === 'RESOURCE_DELETED' ? have : decode(TranscodeJobSchema, event.payload);
  }
  return have;
}

/**
 * Watches topics that change with what a page shows. Call it while constructing
 * the component.
 */
export function watchTopics(
  topics: () => string[],
  sink: { event: (event: ServerEvent) => void; resync: () => void },
): void {
  const events = inject(Events);
  let watched = '';
  let stop: (() => void) | undefined;
  inject(DestroyRef).onDestroy(() => stop?.());
  effect(() => {
    const next = [...topics()].sort();
    untracked(() => {
      if (next.join(' ') !== watched) {
        watched = next.join(' ');
        const previous = stop;
        // The new before the old, so that the socket is never without.
        stop = events.watch(next, sink);
        previous?.();
      }
    });
  });
}

/** The names of the workers, for those who may list them. */
export class WorkerNames {
  private readonly api = inject(ApiClient);
  private readonly names = signal(new Map<string, string>());

  constructor() {
    if (inject(Auth).can(Permission.SERVER_MANAGE)) {
      void this.api
        .get(ListWorkersResponseSchema, '/v1/workers', { query: { pageSize: 200 } })
        .then((r) => this.names.set(new Map(r.workers.map((w) => [w.id, w.displayName || w.id]))))
        .catch(() => undefined);
    }
  }

  of(id: string): string {
    return this.names().get(id) ?? id;
  }
}

/** What can be done to jobs and tasks, asking first and saying how it went. */
export class JobActions {
  private readonly api = inject(ApiClient);
  private readonly dialogs = inject(Dialogs);
  private readonly toasts = inject(Toasts);

  cancel(job: TranscodeJob): Promise<boolean> {
    return this.ask(
      {
        title: 'Cancel this job?',
        message: `What is still to be made of ${jobTitle(job)} will not be.`,
        confirm: 'Cancel job',
        danger: true,
      },
      () => this.api.post(TranscodeJobSchema, `${path(job)}:cancel`),
      'Cancelled.',
    );
  }

  retry(job: TranscodeJob): Promise<boolean> {
    return this.run(() => this.api.post(TranscodeJobSchema, `${path(job)}:retry`), 'Queued again.');
  }

  remove(job: TranscodeJob): Promise<boolean> {
    return this.ask(
      {
        title: 'Delete this job?',
        message: `The record of the job for ${jobTitle(job)} is removed. Copies already made are kept.`,
        confirm: 'Delete',
        danger: true,
      },
      () => this.api.delete(path(job)),
      'Deleted.',
    );
  }

  setPriority(job: TranscodeJob, priority: number): Promise<boolean> {
    return this.run(
      () => this.api.patch(TranscodeJobSchema, path(job), { priority }, ['priority']),
      'Priority changed.',
    );
  }

  cancelTask(task: TranscodeTask): Promise<boolean> {
    return this.run(
      () => this.api.post(TranscodeTaskSchema, `${taskPath(task)}:cancel`),
      'Cancelled.',
    );
  }

  retryTask(task: TranscodeTask): Promise<boolean> {
    return this.run(
      () => this.api.post(TranscodeTaskSchema, `${taskPath(task)}:retry`),
      'Queued again.',
    );
  }

  private async ask(
    confirmation: Parameters<Dialogs['confirm']>[0],
    action: () => Promise<unknown>,
    done: string,
  ): Promise<boolean> {
    return (await this.dialogs.confirm(confirmation)) && this.run(action, done);
  }

  private async run(action: () => Promise<unknown>, done: string): Promise<boolean> {
    try {
      await action();
      this.toasts.show(done, 'success');
      return true;
    } catch (error) {
      this.toasts.show(errorMessage(error), 'error');
      return false;
    }
  }
}

const path = (job: TranscodeJob) => url`/v1/transcodeJobs/${job.id}`;
const taskPath = (task: TranscodeTask) => url`/v1/transcodeJobs/${task.jobId}/tasks/${task.id}`;
