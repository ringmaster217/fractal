import { CdkMenu, CdkMenuItem, CdkMenuTrigger } from '@angular/cdk/menu';
import { DatePipe } from '@angular/common';
import { Component, inject } from '@angular/core';
import { Router } from '@angular/router';

import { Icon } from '../shared/icon';
import { Notices } from './notices';

/** The bell of the top bar. */
@Component({
  selector: 'app-bell',
  imports: [CdkMenu, CdkMenuItem, CdkMenuTrigger, DatePipe, Icon],
  template: `
    <button
      type="button"
      class="btn btn-ghost btn-icon relative"
      [attr.aria-label]="
        notices.unread() ? 'Notifications, ' + notices.unread() + ' new' : 'Notifications'
      "
      [cdkMenuTriggerFor]="menu"
      (cdkMenuOpened)="notices.read()"
    >
      <app-icon name="bell" />
      @if (notices.unread()) {
        <span
          class="absolute top-1 right-1 size-2 rounded-full bg-danger"
          aria-hidden="true"
        ></span>
      }
    </button>
    <ng-template #menu>
      <div cdkMenu class="menu max-h-96 w-80 overflow-y-auto">
        @for (notice of notices.list(); track notice.id) {
          <button
            type="button"
            cdkMenuItem
            class="menu-item h-auto! flex-col items-start! gap-0.5 py-2 text-left"
            (cdkMenuItemTriggered)="go(notice.link)"
          >
            <span class="font-medium whitespace-normal">{{ notice.title }}</span>
            @if (notice.detail) {
              <span class="line-clamp-2 text-[11px] whitespace-normal text-muted">
                {{ notice.detail }}
              </span>
            }
            <span class="text-[10px] text-muted">{{ notice.at | date: 'shortTime' }}</span>
          </button>
        } @empty {
          <p class="px-3 py-2 text-xs text-muted">
            Nothing has gone wrong since you opened Fractal.
          </p>
        }
        @if (notices.list().length) {
          <button type="button" cdkMenuItem class="menu-item" (cdkMenuItemTriggered)="clear()">
            Clear
          </button>
        }
      </div>
    </ng-template>
  `,
})
export class Bell {
  protected readonly notices = inject(Notices);
  private readonly router = inject(Router);

  protected go(link: string[]): void {
    void this.router.navigate(link);
  }

  protected clear(): void {
    this.notices.clear();
  }
}
