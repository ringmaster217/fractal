import { inject } from '@angular/core';
import { type User, UserSchema } from '@gen/fractal/v1/user_pb';

import { ApiClient, url } from '../../core/api/client';
import { errorMessage } from '../../core/api/errors';
import { Dialogs } from '../../shared/dialog';
import { Toasts } from '../../shared/toasts';
import { displayNameOf } from './user-data';

/** Turning users off and removing them. */
export class UserActions {
  private readonly api = inject(ApiClient);
  private readonly dialogs = inject(Dialogs);
  private readonly toasts = inject(Toasts);

  async toggle(user: User): Promise<boolean> {
    if (user.enabled) {
      const sure = await this.dialogs.confirm({
        title: `Disable ${displayNameOf(user)}?`,
        message: 'They cannot sign in or play anything until enabled again.',
        confirm: 'Disable',
        danger: true,
      });
      if (!sure) {
        return false;
      }
    }
    return this.run(
      () =>
        this.api.patch(
          UserSchema,
          url`/v1/users/${user.id}`,
          { enabled: !user.enabled, etag: user.etag },
          ['enabled'],
        ),
      user.enabled ? 'Disabled.' : 'Enabled.',
    );
  }

  /** True once the user is gone. */
  async remove(user: User): Promise<boolean> {
    const sure = await this.dialogs.confirm({
      title: `Delete ${displayNameOf(user)}?`,
      message: 'Their watch history, sign-ins and API keys go with them.',
      confirm: 'Delete user',
      danger: true,
    });
    if (!sure) {
      return false;
    }
    return this.run(
      () => this.api.delete(url`/v1/users/${user.id}`, { query: { etag: user.etag } }),
      'Deleted.',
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
