import { Component, inject } from '@angular/core';
import { Router, RouterLink } from '@angular/router';
import {
  ListTranscodeProfilesResponseSchema,
  type TranscodeProfile,
  TranscodeProfileSchema,
} from '@gen/fractal/v1/transcode_profile_pb';
import { Permission } from '@gen/fractal/v1/user_pb';

import { ApiClient, url } from '../../core/api/client';
import { errorMessage } from '../../core/api/errors';
import { Auth } from '../../core/auth/auth';
import { Dialogs } from '../../shared/dialog';
import { Actions, type MenuAction } from '../../shared/menu';
import { Toasts } from '../../shared/toasts';
import { Toggle } from '../../shared/toggle';
import { Loaded } from '../detail/resource';
import { compareProfiles, kindName, summary } from './profile-data';

const MENU: MenuAction[] = [
  { id: 'edit', label: 'Edit' },
  { id: 'duplicate', label: 'Duplicate' },
  { id: 'remove', label: 'Delete', danger: true },
];

/** The transcode profiles: what can be made of a title. */
@Component({
  selector: 'app-profiles',
  imports: [Actions, RouterLink, Toggle],
  templateUrl: './profiles.html',
})
export class Profiles {
  private readonly api = inject(ApiClient);
  private readonly dialogs = inject(Dialogs);
  private readonly toasts = inject(Toasts);
  private readonly router = inject(Router);
  protected readonly manages = inject(Auth).can(Permission.SERVER_MANAGE);

  protected readonly data = new Loaded<TranscodeProfile[]>();
  protected readonly menu = MENU;
  protected readonly summary = summary;
  protected readonly kind = kindName;

  constructor() {
    void this.load();
  }

  protected load(): Promise<void> {
    return this.data.load(async () => {
      const response = await this.api.get(
        ListTranscodeProfilesResponseSchema,
        '/v1/transcodeProfiles',
        { query: { pageSize: 500 } },
      );
      return response.transcodeProfiles.sort(compareProfiles);
    });
  }

  protected async enable(profile: TranscodeProfile, enabled: boolean): Promise<void> {
    try {
      await this.api.patch(
        TranscodeProfileSchema,
        url`/v1/transcodeProfiles/${profile.id}`,
        { enabled, etag: profile.etag },
        ['enabled'],
      );
    } catch (error) {
      this.toasts.show(errorMessage(error), 'error');
    }
    await this.load();
  }

  protected async act(profile: TranscodeProfile, action: string): Promise<void> {
    if (action === 'edit') {
      await this.router.navigate(['/jobs/profiles', profile.id]);
    } else if (action === 'duplicate') {
      await this.router.navigate(['/jobs/add-profile'], { queryParams: { from: profile.id } });
    } else {
      await this.remove(profile);
    }
  }

  private async remove(profile: TranscodeProfile): Promise<void> {
    const made = profile.renditionCount
      ? `The ${profile.renditionCount} copies made with it stay. `
      : '';
    const sure = await this.dialogs.confirm({
      title: `Delete ${profile.displayName}?`,
      message: `${made}If it is one of the default profiles it is taken out of them.`,
      confirm: 'Delete',
      danger: true,
    });
    if (!sure) {
      return;
    }
    try {
      await this.api.delete(url`/v1/transcodeProfiles/${profile.id}`, {
        query: { etag: profile.etag },
      });
      this.toasts.show('Deleted.', 'success');
    } catch (error) {
      this.toasts.show(errorMessage(error), 'error');
    }
    await this.load();
  }
}
