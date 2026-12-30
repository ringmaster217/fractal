import { Component, DestroyRef, inject, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { ListWorkersResponseSchema, type Worker, Worker_State } from '@gen/fractal/v1/worker_pb';

import { ApiClient } from '../../core/api/client';
import { Dialogs } from '../../shared/dialog';
import { Actions, type MenuAction } from '../../shared/menu';
import { StateTag } from '../../shared/state-tag';
import { Loaded, follow } from '../detail/resource';
import { AddWorkerDialog } from './add-worker-dialog';
import {
  accelerators,
  connected,
  lastSeen,
  persistent,
  resumable,
  stateName,
  WorkerActions,
  workerName,
} from './worker-data';

/** The workers that transcode. */
@Component({
  selector: 'app-workers',
  imports: [Actions, RouterLink, StateTag],
  templateUrl: './workers.html',
})
export class Workers {
  private readonly api = inject(ApiClient);
  private readonly dialogs = inject(Dialogs);
  private readonly actions = new WorkerActions();

  protected readonly data = new Loaded<{ workers: Worker[]; more: boolean }>();
  protected readonly name = workerName;
  protected readonly state = stateName;
  protected readonly seen = lastSeen;
  protected readonly accelerators = accelerators;
  protected readonly persistent = persistent;
  /** When the list was read, so that ages are of a moment. */
  protected readonly read = signal(0);

  constructor() {
    follow(
      () => ['workers'],
      () => void this.load(),
    );
    void this.load();
    inject(DestroyRef).onDestroy(() => this.data.clear());
  }

  protected async load(): Promise<void> {
    await this.data.load(async () => {
      const { workers, nextPageToken } = await this.api.get(
        ListWorkersResponseSchema,
        '/v1/workers',
        { query: { pageSize: 500, orderBy: 'displayName' } },
      );
      return { workers, more: !!nextPageToken };
    });
    this.read.update((n) => n + 1);
  }

  protected summary(workers: Worker[]): string {
    const online = workers.filter(connected).length;
    return `${online} online · ${workers.length - online} offline`;
  }

  protected busy(worker: Worker): boolean {
    return worker.state === Worker_State.BUSY;
  }

  protected menu(worker: Worker): MenuAction[] {
    return [
      resumable(worker) ? { id: 'resume', label: 'Resume' } : { id: 'drain', label: 'Drain' },
      ...(worker.isBuiltinWorker ? [] : [{ id: 'remove', label: 'Delete', danger: true }]),
    ];
  }

  protected async act(worker: Worker, action: string): Promise<void> {
    if (await this.actions[action as 'drain' | 'resume' | 'remove'](worker)) {
      await this.load();
    }
  }

  protected add(): void {
    this.dialogs
      .open<boolean>(AddWorkerDialog, undefined, '34rem')
      .closed.subscribe(() => void this.load());
  }
}
