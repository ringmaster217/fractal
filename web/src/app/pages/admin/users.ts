import { DatePipe } from '@angular/common';
import { Component, inject } from '@angular/core';
import { Router, RouterLink } from '@angular/router';
import { timestampDate } from '@bufbuild/protobuf/wkt';
import { ListUsersResponseSchema, Role, type User } from '@gen/fractal/v1/user_pb';

import { ApiClient } from '../../core/api/client';
import { Avatar } from '../../shared/avatar';
import { Dialogs } from '../../shared/dialog';
import { relativeTime } from '../../shared/format';
import { Actions, type MenuAction } from '../../shared/menu';
import { StateTag } from '../../shared/state-tag';
import { Loaded } from '../detail/resource';
import { AddUserDialog } from './add-user-dialog';
import { UserActions } from './user-actions';
import { displayNameOf, ROLE_NAMES, streamLimit } from './user-data';

/** Who may use the server. */
@Component({
  selector: 'app-users',
  imports: [Actions, Avatar, DatePipe, RouterLink, StateTag],
  templateUrl: './users.html',
})
export class Users {
  private readonly api = inject(ApiClient);
  private readonly dialogs = inject(Dialogs);
  private readonly router = inject(Router);
  private readonly actions = new UserActions();

  protected readonly data = new Loaded<User[]>();
  protected readonly roles = ROLE_NAMES;
  protected readonly limit = streamLimit;
  protected readonly name = displayNameOf;
  protected readonly ago = relativeTime;

  constructor() {
    void this.load();
  }

  protected load(): Promise<void> {
    return this.data.load(async () => {
      const response = await this.api.get(ListUsersResponseSchema, '/v1/users', {
        query: { pageSize: 500, orderBy: 'username' },
      });
      return response.users;
    });
  }

  protected signedIn(user: User): Date | null {
    return user.lastSignInTime ? timestampDate(user.lastSignInTime) : null;
  }

  protected add(): void {
    this.dialogs.open<User>(AddUserDialog).closed.subscribe((user) => {
      if (user) {
        void this.router.navigate(['/admin/users', user.id]);
      }
    });
  }

  protected menu(user: User): MenuAction[] {
    return [
      { id: 'edit', label: 'Edit' },
      { id: 'keys', label: 'API keys' },
      ...(user.role === Role.OWNER
        ? []
        : [
            { id: 'toggle', label: user.enabled ? 'Disable' : 'Enable' },
            { id: 'remove', label: 'Delete', danger: true },
          ]),
    ];
  }

  protected async act(user: User, action: string): Promise<void> {
    if (action === 'edit') {
      await this.router.navigate(['/admin/users', user.id]);
    } else if (action === 'keys') {
      await this.router.navigate(['/admin/api-keys'], { queryParams: { user: user.id } });
    } else {
      await (action === 'toggle' ? this.actions.toggle(user) : this.actions.remove(user));
      await this.load();
    }
  }
}
