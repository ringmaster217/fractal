import { Component, inject } from '@angular/core';
import { RouterLink } from '@angular/router';
import {
  ListStorageLocationsResponseSchema,
  type StorageLocation,
} from '@gen/fractal/v1/storage_location_pb';

import { ApiClient } from '../../core/api/client';
import { Actions } from '../../shared/menu';
import { StateTag } from '../../shared/state-tag';
import { follow, Loaded } from '../detail/resource';
import { CapacityBar } from './capacity-bar';
import { stateName, stateNote, StorageActions } from './storage-actions';

/** The folders transcodes are written to. */
@Component({
  selector: 'app-storage-list',
  imports: [Actions, CapacityBar, RouterLink, StateTag],
  templateUrl: './storage-list.html',
})
export class StorageList {
  private readonly api = inject(ApiClient);
  protected readonly actions = new StorageActions();

  protected readonly data = new Loaded<StorageLocation[]>();
  protected readonly state = stateName;
  protected readonly note = stateNote;

  constructor() {
    follow(
      () => ['storageLocations'],
      () => void this.load(),
    );
    void this.load();
  }

  protected load(): Promise<void> {
    return this.data.load(async () => {
      const response = await this.api.get(
        ListStorageLocationsResponseSchema,
        '/v1/storageLocations',
        { query: { pageSize: 200, orderBy: 'displayName' } },
      );
      return response.storageLocations;
    });
  }

  protected async add(): Promise<void> {
    if (await this.actions.edit(null)) {
      await this.load();
    }
  }

  protected async act(location: StorageLocation, action: string): Promise<void> {
    if (await this.actions.act(location, action)) {
      await this.load();
    }
  }
}
