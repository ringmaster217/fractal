import { Component, DestroyRef, inject } from '@angular/core';
import { type Health, HealthCheck_Status as Status, HealthSchema } from '@gen/fractal/v1/health_pb';
import { type TranscodeTask_Type } from '@gen/fractal/v1/transcode_task_pb';

import { ApiClient } from '../../core/api/client';
import { formatBytes, seconds } from '../../shared/format';
import { StateTag, type Tone } from '../../shared/state-tag';
import { Loaded } from '../detail/resource';
import { TASK_TYPES } from '../jobs/job-data';

const EVERY_MS = 10_000;

const TONES: Record<Status, Tone> = {
  [Status.STATUS_UNSPECIFIED]: 'neutral',
  [Status.OK]: 'success',
  [Status.DEGRADED]: 'warn',
  [Status.FAILED]: 'danger',
  [Status.RUNNING]: 'accent',
};

/** How the parts of the server are doing. */
@Component({
  selector: 'app-health',
  imports: [StateTag],
  templateUrl: './health.html',
})
export class HealthPage {
  private readonly api = inject(ApiClient);

  protected readonly data = new Loaded<Health>();
  protected readonly bytes = formatBytes;
  protected readonly tone = (status: Status) => TONES[status];
  protected readonly state = (status: Status) => Status[status];
  protected readonly type = (type: TranscodeTask_Type) => TASK_TYPES[type];

  constructor() {
    const timer = setInterval(() => void this.load(), EVERY_MS);
    inject(DestroyRef).onDestroy(() => clearInterval(timer));
    void this.load();
  }

  protected load(): Promise<void> {
    return this.data.load(() => this.api.get(HealthSchema, '/v1/health'));
  }

  protected latency(health: Health): string {
    const ms = seconds(health.databaseLatency) * 1000;
    return `${ms < 10 ? ms.toFixed(1) : Math.round(ms)} ms`;
  }

  protected check(name: string): string {
    const [kind, id] = name.split(':');
    const label = { database: 'Database', migrations: 'Migrations', operations: 'Operations' }[
      kind
    ];
    return label ?? { storage: `Storage ${id}`, imageCache: 'Image cache' }[kind] ?? name;
  }
}
