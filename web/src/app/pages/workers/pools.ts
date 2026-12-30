import { DatePipe } from '@angular/common';
import { Component, inject } from '@angular/core';
import { timestampDate } from '@bufbuild/protobuf/wkt';
import {
  ListWorkerPoolsResponseSchema,
  RotateEnrollmentTokenRequestSchema,
  type WorkerPool,
  WorkerPoolSchema,
} from '@gen/fractal/v1/worker_pb';

import { ApiClient } from '../../core/api/client';
import { errorMessage } from '../../core/api/errors';
import { Dialogs } from '../../shared/dialog';
import { formatDuration, seconds } from '../../shared/format';
import { Actions, type MenuAction } from '../../shared/menu';
import { StateTag } from '../../shared/state-tag';
import { Toasts } from '../../shared/toasts';
import { follow, Loaded } from '../detail/resource';
import { PoolDialog } from './pool-dialog';
import { RotateDialog, type Rotation } from './rotate-dialog';
import { labelText, poolPath } from './worker-data';

const MENU: MenuAction[] = [
  { id: 'edit', label: 'Edit' },
  { id: 'rotate', label: 'New enrollment token' },
  { id: 'remove', label: 'Delete', danger: true },
];

/** The pools that ephemeral workers enroll in. */
@Component({
  selector: 'app-pools',
  imports: [Actions, DatePipe, StateTag],
  templateUrl: './pools.html',
})
export class Pools {
  private readonly api = inject(ApiClient);
  private readonly dialogs = inject(Dialogs);
  private readonly toasts = inject(Toasts);

  protected readonly data = new Loaded<WorkerPool[]>();
  protected readonly menu = MENU;
  protected readonly labels = labelText;

  constructor() {
    // Workers coming and going is what changes a pool's numbers.
    follow(
      () => ['workers', ...(this.data.value() ?? []).map((p) => `workerPools/${p.id}`)],
      () => void this.load(),
    );
    void this.load();
  }

  protected load(): Promise<void> {
    return this.data.load(async () => {
      const response = await this.api.get(ListWorkerPoolsResponseSchema, '/v1/workerPools', {
        query: { pageSize: 200, orderBy: 'displayName' },
      });
      return response.workerPools;
    });
  }

  protected expires(pool: WorkerPool): Date | null {
    return pool.enrollmentTokenExpireTime ? timestampDate(pool.enrollmentTokenExpireTime) : null;
  }

  protected done(pool: WorkerPool): string {
    const stats = pool.aggregateStats;
    if (!stats?.tasksSucceeded && !stats?.tasksFailed) {
      return 'Nothing yet';
    }
    const failed = stats.tasksFailed ? `, ${stats.tasksFailed} failed` : '';
    const spent = formatDuration(seconds(stats.totalProcessingTime));
    return `${stats.tasksSucceeded} tasks${failed} in ${spent}`;
  }

  protected add(): void {
    this.open(null);
  }

  private open(pool: WorkerPool | null): void {
    this.dialogs
      .open<boolean, WorkerPool | null>(PoolDialog, pool, '38rem')
      .closed.subscribe(() => void this.load());
  }

  protected async act(pool: WorkerPool, action: string): Promise<void> {
    if (action === 'edit') {
      this.open(pool);
    } else if (action === 'rotate') {
      this.rotate(pool);
    } else {
      await this.remove(pool);
    }
  }

  private rotate(pool: WorkerPool): void {
    this.dialogs
      .open<void, Rotation>(
        RotateDialog,
        {
          title: `New enrollment token for ${pool.displayName}`,
          holder: 'Whatever starts the workers',
          enrolls: true,
          run: async (graceSeconds) => {
            const made = await this.api.post(
              WorkerPoolSchema,
              `${poolPath(pool.id)}:rotateEnrollmentToken`,
              { schema: RotateEnrollmentTokenRequestSchema, value: { graceSeconds } },
            );
            return made.enrollmentToken;
          },
        },
        '34rem',
      )
      .closed.subscribe(() => void this.load());
  }

  private async remove(pool: WorkerPool): Promise<void> {
    const force = pool.activeWorkerCount > 0;
    const sure = await this.dialogs.confirm({
      title: `Delete ${pool.displayName}?`,
      message: force
        ? `It has ${pool.activeWorkerCount} workers. They finish what they hold, are given no more and are then gone.`
        : 'Its enrollment token stops working.',
      confirm: 'Delete',
      danger: true,
    });
    if (!sure) {
      return;
    }
    try {
      await this.api.delete(poolPath(pool.id), { query: { force: force || undefined } });
      this.toasts.show('Deleted.', 'success');
    } catch (error) {
      this.toasts.show(errorMessage(error), 'error');
    }
    await this.load();
  }
}
