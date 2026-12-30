import { inject } from '@angular/core';
import { timestampDate } from '@bufbuild/protobuf/wkt';
import { HardwareAccelerationSettings_Backend as Backend } from '@gen/fractal/v1/encoding_pb';
import {
  type Worker,
  Worker_Class,
  Worker_State,
  type WorkerCapabilities,
  WorkerSchema,
} from '@gen/fractal/v1/worker_pb';

import { ApiClient, url } from '../../core/api/client';
import { errorMessage } from '../../core/api/errors';
import { Dialogs } from '../../shared/dialog';
import { relativeTime } from '../../shared/format';
import { Toasts } from '../../shared/toasts';

const BACKENDS: Record<Backend, string> = {
  [Backend.BACKEND_UNSPECIFIED]: 'Unknown',
  [Backend.NVENC]: 'NVENC',
  [Backend.QSV]: 'Quick Sync',
  [Backend.VAAPI]: 'VA-API',
  [Backend.VIDEOTOOLBOX]: 'VideoToolbox',
  [Backend.AMF]: 'AMF',
  [Backend.V4L2M2M]: 'V4L2',
  [Backend.RKMPP]: 'Rockchip MPP',
};

export const backendName = (backend: Backend) => BACKENDS[backend] ?? String(backend);

export const stateName = (worker: Worker) => Worker_State[worker.state];

export const persistent = (worker: Worker) => worker.workerClass === Worker_Class.PERSISTENT;

export const workerName = (worker: Worker) => worker.displayName || worker.id;

export const workerPath = (id: string) => url`/v1/workers/${id}`;

/** Whether a session is being kept up with it. */
export function connected(worker: Worker): boolean {
  switch (worker.state) {
    case Worker_State.REGISTERING:
    case Worker_State.IDLE:
    case Worker_State.BUSY:
    case Worker_State.DRAINING:
      return true;
  }
  return false;
}

/**
 * When it was last heard from. Heartbeats are not told as events, so for one
 * that is connected there is no age to show.
 */
export function lastSeen(worker: Worker): string {
  if (connected(worker)) {
    return 'Now';
  }
  const at = worker.lastHeartbeatTime;
  return at ? relativeTime(timestampDate(at)) : 'Never';
}

export function accelerators(capabilities?: WorkerCapabilities): string {
  const names = capabilities?.accelerators.map((a) => a.name || backendName(a.backend)) ?? [];
  return names.join(', ');
}

/** Whether it may be given work again. */
export const resumable = (worker: Worker) =>
  worker.state === Worker_State.DRAINING || !worker.enabled;

export function labelText(labels: Record<string, string>): string {
  return Object.entries(labels)
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([key, value]) => `${key}=${value}`)
    .join('\n');
}

/** Reads "key=value" lines; null if a line is not one. */
export function readLabels(text: string): Record<string, string> | null {
  const labels: Record<string, string> = {};
  for (const line of text.split('\n')) {
    if (!line.trim()) {
      continue;
    }
    const at = line.indexOf('=');
    if (at < 1) {
      return null;
    }
    labels[line.slice(0, at).trim()] = line.slice(at + 1).trim();
  }
  return labels;
}

/** What can be done to workers, asking first and saying how it went. */
export class WorkerActions {
  private readonly api = inject(ApiClient);
  private readonly dialogs = inject(Dialogs);
  private readonly toasts = inject(Toasts);

  drain(worker: Worker): Promise<boolean> {
    return this.run(
      () => this.api.post(WorkerSchema, `${workerPath(worker.id)}:drain`),
      'Draining: it finishes what it holds and is given no more.',
    );
  }

  resume(worker: Worker): Promise<boolean> {
    return this.run(
      () => this.api.post(WorkerSchema, `${workerPath(worker.id)}:resume`),
      'Resumed.',
    );
  }

  async remove(worker: Worker): Promise<boolean> {
    // One that is at work goes only by force.
    const force =
      connected(worker) && (worker.state !== Worker_State.DRAINING || worker.activeTaskCount > 0);
    const after = force
      ? 'It is connected: what it is working on goes back in the queue.'
      : 'Jobs pinned to it may then run anywhere.';
    const sure = await this.dialogs.confirm({
      title: `Delete ${workerName(worker)}?`,
      message: persistent(worker) ? `Its token stops working. ${after}` : after,
      confirm: 'Delete',
      danger: true,
    });
    return (
      sure &&
      this.run(
        () => this.api.delete(workerPath(worker.id), { query: { force: force || undefined } }),
        'Deleted.',
      )
    );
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

export const poolPath = (id: string) => url`/v1/workerPools/${id}`;
