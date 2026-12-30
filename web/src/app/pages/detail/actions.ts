import { inject, Injectable } from '@angular/core';
import { file_fractal_v1_catalog } from '@gen/fractal/v1/catalog_pb';
import { file_fractal_v1_movie } from '@gen/fractal/v1/movie_pb';
import { OperationSchema } from '@gen/fractal/v1/operation_pb';
import { file_fractal_v1_tv } from '@gen/fractal/v1/tv_pb';
import { BatchMarkPlayedRequestSchema, WatchStateSchema } from '@gen/fractal/v1/watch_state_pb';
import { EmptySchema } from '@bufbuild/protobuf/wkt';

import { ApiClient, url } from '../../core/api/client';
import { register } from '../../core/api/decode';
import { errorMessage } from '../../core/api/errors';
import { Dialogs } from '../../shared/dialog';
import { Toasts } from '../../shared/toasts';

// What a refresh of metadata packs into its operation.
[file_fractal_v1_catalog, file_fractal_v1_movie, file_fractal_v1_tv].forEach(register);

const POLL_MS = 1000;
const POLLS = 60;

export type ItemField = 'movieId' | 'episodeId' | 'tvShowId';

/**
 * The things done to a title from its page. Each says how it went, and answers
 * whether the page should read the title again.
 */
@Injectable({ providedIn: 'root' })
export class TitleActions {
  private readonly api = inject(ApiClient);
  private readonly toasts = inject(Toasts);
  private readonly dialogs = inject(Dialogs);

  favorite(field: ItemField, id: string, favorite: boolean): Promise<boolean> {
    return this.attempt(async () => {
      await this.api.patch(
        WatchStateSchema,
        url`/v1/users/me/watchStates/${id}`,
        { item: { case: field, value: id }, favorite },
        ['favorite'],
        { query: { allowMissing: true } },
      );
    });
  }

  played(id: string, played: boolean): Promise<boolean> {
    const verb = played ? 'markPlayed' : 'markUnplayed';
    return this.attempt(async () => {
      await this.api.post(
        WatchStateSchema,
        `${url`/v1/users/me/watchStates/${id}`}:${verb}`,
        undefined,
      );
    });
  }

  /** Every episode of a show, or of one season of it. */
  playedAll(tvShowId: string, seasonNumber: number | undefined, played: boolean): Promise<boolean> {
    const verb = played ? 'markPlayed' : 'markUnplayed';
    return this.attempt(async () => {
      await this.api.post(EmptySchema, `/v1/users/me/watchStates:${verb}`, {
        schema: BatchMarkPlayedRequestSchema,
        value: { tvShowId, seasonNumber },
      });
    });
  }

  /** Looks the title up again, and waits for the answer. */
  refresh(path: string): Promise<boolean> {
    return this.attempt(async () => {
      let operation = await this.api.post(OperationSchema, `${path}:refreshMetadata`);
      this.toasts.show('Looking up metadata…');
      for (let poll = 0; !operation.done && poll < POLLS; poll++) {
        await new Promise((resolve) => setTimeout(resolve, POLL_MS));
        operation = await this.api.get(OperationSchema, url`/v1/operations/${operation.id}`);
      }
      if (operation.result.case === 'error') {
        this.toasts.show(operation.result.value.message, 'error');
      } else if (operation.done) {
        this.toasts.show('Metadata refreshed.', 'success');
      } else {
        this.toasts.show('The lookup is still running.');
      }
    });
  }

  /** Takes a title out of the catalog, once the user is sure. */
  async delete(path: string, etag: string, title: string): Promise<boolean> {
    const sure = await this.dialogs.confirm({
      title: `Delete ${title}?`,
      message:
        'It leaves the catalog along with its transcoded copies. The source files stay on disk, so the next scan adds it again.',
      confirm: 'Delete',
      danger: true,
    });
    if (!sure) {
      return false;
    }
    return this.attempt(async () => {
      await this.api.delete(path, { query: { etag } });
      this.toasts.show(`Deleted ${title}.`, 'success');
    });
  }

  private async attempt(work: () => Promise<void>): Promise<boolean> {
    try {
      await work();
      return true;
    } catch (error) {
      this.toasts.show(errorMessage(error), 'error');
      return false;
    }
  }
}
