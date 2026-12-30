import { DatePipe } from '@angular/common';
import { Component, computed, effect, inject, input, untracked } from '@angular/core';
import { Router, RouterLink } from '@angular/router';
import { timestampDate } from '@bufbuild/protobuf/wkt';
import { type StorageLocation, StorageLocationSchema } from '@gen/fractal/v1/storage_location_pb';

import { ApiClient } from '../../core/api/client';
import { formatBytes } from '../../shared/format';
import { StateTag } from '../../shared/state-tag';
import { follow, Loaded } from '../detail/resource';
import { CapacityBar } from './capacity-bar';
import { locationPath, stateName, stateNote, StorageActions } from './storage-actions';

/** One storage location and how its disk is taken. */
@Component({
  selector: 'app-storage-page',
  imports: [CapacityBar, DatePipe, RouterLink, StateTag],
  templateUrl: './storage-page.html',
})
export class StoragePage {
  private readonly api = inject(ApiClient);
  private readonly router = inject(Router);
  protected readonly actions = new StorageActions();

  /** From the route. */
  readonly location = input.required<string>();

  protected readonly data = new Loaded<StorageLocation>();
  protected readonly state = stateName;
  protected readonly note = stateNote;

  protected readonly details = computed(() => {
    const l = this.data.value()!;
    return [
      { label: 'Capacity', value: formatBytes(l.capacityBytes) },
      { label: 'Free on disk', value: formatBytes(l.availableBytes) },
      { label: 'Kept free', value: formatBytes(l.reservedBytes) },
      { label: 'Promised to pending jobs', value: formatBytes(l.pendingBytes) },
      { label: 'Free for more jobs', value: formatBytes(l.effectiveAvailableBytes) },
      { label: 'Held by transcodes', value: formatBytes(l.usedBytes) },
      { label: 'Copies', value: String(l.renditionCount) },
    ];
  });

  protected readonly created = computed(() => {
    const at = this.data.value()!.createTime;
    return at ? timestampDate(at) : null;
  });

  constructor() {
    follow(
      () => ['storageLocations'],
      () => void this.load(),
      (event) => event.resourceId === this.location(),
    );
    effect(() => {
      this.location();
      untracked(() => {
        this.data.clear();
        void this.load();
      });
    });
  }

  private load(): Promise<void> {
    const id = this.location();
    return this.data.load(
      () => this.api.get(StorageLocationSchema, locationPath(id)),
      'There is no such storage location.',
    );
  }

  protected async act(location: StorageLocation, action: string): Promise<void> {
    if (!(await this.actions.act(location, action))) {
      return;
    }
    await this.load();
    if (action === 'remove' && !this.data.value()) {
      await this.router.navigateByUrl('/admin/storage');
    }
  }
}
