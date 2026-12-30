import { DatePipe } from '@angular/common';
import { Component, computed, effect, inject, input, signal, untracked } from '@angular/core';
import { Router, RouterLink } from '@angular/router';
import { timestampDate } from '@bufbuild/protobuf/wkt';
import {
  RotateWorkerTokenRequestSchema,
  RotateWorkerTokenResponseSchema,
  type Worker,
  WorkerSchema,
} from '@gen/fractal/v1/worker_pb';
import { ListWorkerLeasesResponseSchema, type TaskLease } from '@gen/fractal/v1/worker_api_pb';

import { ApiClient } from '../../core/api/client';
import { ApiError, errorMessage } from '../../core/api/errors';
import { Dialogs } from '../../shared/dialog';
import { formatBytes, formatDuration, seconds } from '../../shared/format';
import { StateTag } from '../../shared/state-tag';
import { Toasts } from '../../shared/toasts';
import { Toggle } from '../../shared/toggle';
import { follow, Loaded } from '../detail/resource';
import { taskName } from '../jobs/job-data';
import { RotateDialog, type Rotation } from './rotate-dialog';
import {
  accelerators,
  backendName,
  connected,
  labelText,
  lastSeen,
  persistent,
  readLabels,
  resumable,
  stateName,
  WorkerActions,
  workerName,
  workerPath,
} from './worker-data';

interface Draft {
  displayName: string;
  maxConcurrentTasks: string;
  labels: string;
  enabled: boolean;
}

const draftOf = (worker: Worker): Draft => ({
  displayName: worker.displayName,
  maxConcurrentTasks: String(worker.maxConcurrentTasks),
  labels: labelText(worker.labels),
  enabled: worker.enabled,
});

/** One worker: what it is, what it holds and how it is to be used. */
@Component({
  selector: 'app-worker-page',
  imports: [DatePipe, RouterLink, StateTag, Toggle],
  templateUrl: './worker-page.html',
})
export class WorkerPage {
  private readonly api = inject(ApiClient);
  private readonly router = inject(Router);
  private readonly dialogs = inject(Dialogs);
  private readonly toasts = inject(Toasts);
  private readonly actions = new WorkerActions();

  /** From the route. */
  readonly worker = input.required<string>();

  protected readonly data = new Loaded<Worker>();
  protected readonly leases = signal<TaskLease[]>([]);
  /** What the form holds, and the worker it was taken from. */
  protected readonly draft = signal<Draft | null>(null);
  private base: Worker | null = null;
  protected readonly saving = signal(false);
  protected readonly error = signal('');
  private readonly failure = signal<ApiError | null>(null);
  private readonly badLabels = signal(false);

  protected readonly name = workerName;
  protected readonly state = stateName;
  protected readonly seen = lastSeen;
  protected readonly connected = connected;
  protected readonly persistent = persistent;
  protected readonly resumable = resumable;
  protected readonly accelerators = accelerators;
  protected readonly backend = backendName;
  protected readonly taskName = taskName;
  protected readonly bytes = formatBytes;

  protected readonly dirty = computed(() => {
    const worker = this.data.value();
    const draft = this.draft();
    return !!worker && !!draft && JSON.stringify(draft) !== JSON.stringify(draftOf(worker));
  });

  protected readonly details = computed(() => {
    const w = this.data.value()!;
    const c = w.capabilities;
    return [
      { label: 'Kind', value: persistent(w) ? 'Persistent' : 'Ephemeral' },
      { label: 'Pool', value: w.poolId },
      { label: 'Host', value: w.hostname },
      { label: 'Address', value: w.ipAddress },
      { label: 'Version', value: w.version },
      { label: 'Platform', value: c?.platform },
      { label: 'FFmpeg', value: c?.ffmpegVersion },
      { label: 'Processors', value: c?.cpuCount ? String(c.cpuCount) : '' },
      { label: 'Memory', value: c?.memoryBytes ? formatBytes(c.memoryBytes) : '' },
      { label: 'Jobs pinned to it', value: String(w.pinnedJobCount) },
    ].filter((d) => d.value);
  });

  protected readonly does = computed(() => {
    const c = this.data.value()!.capabilities;
    return [
      c?.supportsRendition && 'Video',
      c?.supportsAudioRendition && 'Audio',
      c?.supportsTranscription && 'Transcripts',
      c?.supportsTrickplay && 'Seek previews',
      c?.supportsMarkerDetection && 'Markers',
    ]
      .filter((s) => s)
      .join(', ');
  });

  protected readonly statistics = computed(() => {
    const s = this.data.value()!.stats;
    return [
      { label: 'Tasks succeeded', value: String(s?.tasksSucceeded ?? 0) },
      { label: 'Tasks failed', value: String(s?.tasksFailed ?? 0) },
      { label: 'Leases expired', value: String(s?.leasesExpired ?? 0) },
      { label: 'Time spent', value: formatDuration(seconds(s?.totalProcessingTime)) },
      { label: 'Media processed', value: formatDuration(seconds(s?.totalMediaDuration)) },
      {
        label: 'Average speed',
        value: s?.averageSpeedFactor ? `${s.averageSpeedFactor.toFixed(1)}×` : '—',
      },
      { label: 'Written', value: formatBytes(s?.bytesWritten ?? 0n) },
    ];
  });

  protected readonly times = computed(() => {
    const w = this.data.value()!;
    return [
      { label: 'Added', at: w.createTime },
      { label: 'Registered', at: w.registerTime },
      { label: 'Expires', at: w.expireTime },
    ].flatMap(({ label, at }) => (at ? [{ label, at: timestampDate(at) }] : []));
  });

  constructor() {
    follow(
      () => [`workers/${this.worker()}`],
      () => void this.load(),
      (event) => event.type !== 'RESOURCE_DELETED',
    );
    effect(() => {
      this.worker();
      untracked(() => {
        this.data.clear();
        this.draft.set(null);
        this.leases.set([]);
        void this.load();
      });
    });
  }

  protected async load(): Promise<void> {
    const id = this.worker();
    await this.data.load(
      () => this.api.get(WorkerSchema, workerPath(id)),
      'There is no such worker. It may have been deleted.',
    );
    const worker = this.data.value();
    // Changes being made are kept; the form otherwise follows the worker.
    if (worker && (!this.draft() || !this.edited())) {
      this.reset(worker);
    }
    try {
      const { leases } = await this.api.get(
        ListWorkerLeasesResponseSchema,
        `${workerPath(id)}/leases`,
        { query: { pageSize: 100 } },
      );
      this.leases.set(leases);
    } catch {
      this.leases.set([]);
    }
  }

  protected ends(lease: TaskLease): Date {
    return timestampDate(lease.leaseExpireTime!);
  }

  private edited(): boolean {
    return !!this.base && JSON.stringify(this.draft()) !== JSON.stringify(draftOf(this.base));
  }

  private reset(worker: Worker): void {
    this.base = worker;
    this.draft.set(draftOf(worker));
  }

  protected discard(): void {
    this.reset(this.data.value()!);
    this.error.set('');
    this.failure.set(null);
    this.badLabels.set(false);
  }

  protected edit(change: Partial<Draft>): void {
    this.draft.update((draft) => ({ ...draft!, ...change }));
  }

  protected problem(field: string): string | undefined {
    if (field === 'labels' && this.badLabels()) {
      return 'Each line must be key=value.';
    }
    return this.failure()?.violation(field);
  }

  protected async save(event: Event): Promise<void> {
    event.preventDefault();
    const draft = this.draft()!;
    const base = this.base!;
    const was = draftOf(base);
    const labels = readLabels(draft.labels);
    this.badLabels.set(!labels);
    this.error.set('');
    this.failure.set(null);
    if (!labels) {
      return;
    }
    const changed = [
      draft.displayName !== was.displayName && 'displayName',
      draft.maxConcurrentTasks !== was.maxConcurrentTasks && 'maxConcurrentTasks',
      draft.labels !== was.labels && 'labels',
      draft.enabled !== was.enabled && 'enabled',
    ].filter((field) => field !== false);
    if (!changed.length) {
      return;
    }
    this.saving.set(true);
    try {
      const saved = await this.api.patch(
        WorkerSchema,
        workerPath(base.id),
        {
          displayName: draft.displayName,
          maxConcurrentTasks: Number(draft.maxConcurrentTasks) || 0,
          labels,
          enabled: draft.enabled,
          etag: base.etag,
        },
        changed,
      );
      this.data.value.set(saved);
      this.reset(saved);
      this.toasts.show('Saved.', 'success');
    } catch (error) {
      if (error instanceof ApiError && error.status === 'ABORTED') {
        this.draft.set(null);
        await this.load();
        this.error.set(
          'The worker was changed meanwhile. It was read again: make your changes anew.',
        );
      } else {
        this.failure.set(error instanceof ApiError ? error : null);
        this.error.set(errorMessage(error));
      }
    } finally {
      this.saving.set(false);
    }
  }

  protected async act(action: 'drain' | 'resume' | 'remove'): Promise<void> {
    if (!(await this.actions[action](this.data.value()!))) {
      return;
    }
    if (action === 'remove') {
      await this.router.navigateByUrl('/jobs/workers');
    } else {
      await this.load();
    }
  }

  protected rotate(): void {
    const worker = this.data.value()!;
    this.dialogs
      .open<void, Rotation>(
        RotateDialog,
        {
          title: `New token for ${workerName(worker)}`,
          holder: 'The worker',
          workerId: worker.id,
          run: async (graceSeconds) => {
            const response = await this.api.post(
              RotateWorkerTokenResponseSchema,
              `${workerPath(worker.id)}:rotateRegistrationToken`,
              { schema: RotateWorkerTokenRequestSchema, value: { graceSeconds } },
            );
            return response.registrationToken;
          },
        },
        '34rem',
      )
      .closed.subscribe(() => void this.load());
  }
}
