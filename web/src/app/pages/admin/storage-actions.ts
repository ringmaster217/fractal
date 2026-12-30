import { inject } from '@angular/core';
import {
  type StorageLocation,
  StorageLocation_State as State,
  StorageLocationSchema,
} from '@gen/fractal/v1/storage_location_pb';

import { ApiClient, url } from '../../core/api/client';
import { errorMessage } from '../../core/api/errors';
import { Dialogs } from '../../shared/dialog';
import { type MenuAction } from '../../shared/menu';
import { Toasts } from '../../shared/toasts';
import { StorageDialog } from './storage-dialog';

export const locationPath = (id: string) => url`/v1/storageLocations/${id}`;

export const stateName = (location: StorageLocation) => State[location.state];

/** What a state other than OK means. */
export function stateNote(location: StorageLocation): string {
  switch (location.state) {
    case State.DEGRADED:
      return 'The folder refuses writes. What is there still plays, and nothing new is put there.';
    case State.UNREACHABLE:
      return (
        'The folder is missing or does not hold this location’s marker, as when a drive is not ' +
        'mounted. Nothing is written there.'
      );
  }
  return '';
}

/** What can be done to a storage location. */
export class StorageActions {
  private readonly api = inject(ApiClient);
  private readonly dialogs = inject(Dialogs);
  private readonly toasts = inject(Toasts);

  menu(location: StorageLocation): MenuAction[] {
    return [
      { id: 'edit', label: 'Edit' },
      ...(location.isDefault ? [] : [{ id: 'default', label: 'Make default' }]),
      { id: 'toggle', label: location.enabled ? 'Disable' : 'Enable' },
      ...(location.state === State.UNREACHABLE
        ? [{ id: 'adopt', label: 'Mark folder again' }]
        : []),
      { id: 'remove', label: 'Delete', danger: true },
    ];
  }

  /** Does what was chosen; true once something may have changed. */
  async act(location: StorageLocation, action: string): Promise<boolean> {
    switch (action) {
      case 'edit':
        return this.edit(location);
      case 'default':
        return this.patch(location, { isDefault: true }, ['isDefault'], 'Now the default.');
      case 'toggle':
        return this.patch(
          location,
          { enabled: !location.enabled },
          ['enabled'],
          location.enabled ? 'Disabled.' : 'Enabled.',
        );
      case 'adopt':
        return this.adopt(location);
      default:
        return this.remove(location);
    }
  }

  edit(location: StorageLocation | null): Promise<boolean> {
    return new Promise((resolve) => {
      this.dialogs
        .open<boolean, StorageLocation | null>(StorageDialog, location, '34rem')
        .closed.subscribe((changed) => resolve(!!changed));
    });
  }

  private async adopt(location: StorageLocation): Promise<boolean> {
    const sure = await this.dialogs.confirm({
      title: `Use ${location.path} as it is now?`,
      message:
        'The folder is marked as this location again. Do this only if it is the right folder: ' +
        'if a drive is not mounted, transcodes would fill the disk under it.',
      confirm: 'Mark folder',
    });
    return sure && this.patch(location, { path: location.path }, ['path'], 'Marked.');
  }

  private async remove(location: StorageLocation): Promise<boolean> {
    const sure = await this.dialogs.confirm({
      title: `Delete ${location.displayName}?`,
      message:
        'The server stops using the folder. Only a location that holds no transcodes can be deleted.',
      confirm: 'Delete',
      danger: true,
    });
    if (!sure) {
      return false;
    }
    return this.run(
      () => this.api.delete(locationPath(location.id), { query: { etag: location.etag } }),
      'Deleted.',
    );
  }

  private patch(
    location: StorageLocation,
    value: { isDefault?: boolean; enabled?: boolean; path?: string },
    mask: string[],
    done: string,
  ): Promise<boolean> {
    return this.run(
      () =>
        this.api.patch(
          StorageLocationSchema,
          locationPath(location.id),
          { ...value, etag: location.etag },
          mask,
        ),
      done,
    );
  }

  private async run(action: () => Promise<unknown>, done: string): Promise<boolean> {
    try {
      await action();
      this.toasts.show(done, 'success');
    } catch (error) {
      this.toasts.show(errorMessage(error), 'error');
    }
    return true;
  }
}
