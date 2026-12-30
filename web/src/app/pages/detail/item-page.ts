import { computed, inject, signal } from '@angular/core';
import {
  DeleteRenditionsRequestSchema,
  DeleteRenditionsResponseSchema,
} from '@gen/fractal/v1/catalog_pb';
import {
  ListTranscodeJobsResponseSchema,
  type TranscodeJob,
  TranscodeJobSchema,
  TranscodeItemRequestSchema,
} from '@gen/fractal/v1/transcode_job_pb';
import { Permission } from '@gen/fractal/v1/user_pb';

import { ApiClient } from '../../core/api/client';
import { errorMessage } from '../../core/api/errors';
import { Auth } from '../../core/auth/auth';
import { Dialogs } from '../../shared/dialog';
import { formatBytes } from '../../shared/format';
import { Toasts } from '../../shared/toasts';
import { TitleActions } from './actions';
import { type TranscodeChoice, TranscodeDialog, type TranscodeRequest } from './transcode-dialog';

/** What the pages of titles share: who may do what, and how. */
export class TitlePermissions {
  private readonly auth = inject(Auth);

  readonly edit = computed(() => this.auth.can(Permission.METADATA_EDIT));
  readonly remove = computed(() => this.auth.can(Permission.MEDIA_DELETE));
  readonly transcode = computed(() => this.auth.can(Permission.TRANSCODE_MANAGE));
}

/** What a movie's page and an episode's share. */
export class ItemPage {
  protected readonly api = inject(ApiClient);
  protected readonly dialogs = inject(Dialogs);
  protected readonly toasts = inject(Toasts);
  protected readonly actions = inject(TitleActions);
  protected readonly may = new TitlePermissions();

  /** The latest job made for the item. */
  protected readonly job = signal<TranscodeJob | null>(null);

  protected async readJob(field: 'movieId' | 'episodeId', id: string): Promise<void> {
    if (!this.may.transcode()) {
      return;
    }
    try {
      const { transcodeJobs } = await this.api.get(
        ListTranscodeJobsResponseSchema,
        '/v1/transcodeJobs',
        { query: { filter: `${field} = "${id}"`, orderBy: 'createTime desc', pageSize: 1 } },
      );
      this.job.set(transcodeJobs[0] ?? null);
    } catch {
      this.job.set(null);
    }
  }

  protected queueTranscode(path: string, title: string): void {
    const run = async (choice: TranscodeChoice) => {
      await this.api.post(TranscodeJobSchema, `${path}:transcode`, {
        schema: TranscodeItemRequestSchema,
        value: choice,
      });
      return 'Queued for transcoding.';
    };
    this.dialogs
      .open<string, TranscodeRequest>(TranscodeDialog, {
        title: `Transcode ${title}`,
        many: false,
        run,
      })
      .closed.subscribe((said) => {
        if (said) {
          this.toasts.show(said, 'success');
        }
      });
  }

  /** Deletes a profile's copies of the item; answers whether any went. */
  protected async deleteCopies(path: string, profileId: string): Promise<boolean> {
    const sure = await this.dialogs.confirm({
      title: 'Delete transcoded copies?',
      message: `The copies made by the profile ${profileId} are removed from disk. They can be made again.`,
      confirm: 'Delete',
      danger: true,
    });
    if (!sure) {
      return false;
    }
    try {
      const { freedBytes } = await this.api.post(
        DeleteRenditionsResponseSchema,
        `${path}:deleteRenditions`,
        { schema: DeleteRenditionsRequestSchema, value: { profileIds: [profileId] } },
      );
      this.toasts.show(`Deleted, freeing ${formatBytes(freedBytes)}.`, 'success');
      return true;
    } catch (error) {
      this.toasts.show(errorMessage(error), 'error');
      return false;
    }
  }
}
