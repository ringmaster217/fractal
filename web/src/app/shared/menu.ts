import { CdkMenu, CdkMenuItem, CdkMenuTrigger } from '@angular/cdk/menu';
import { Component, input, output } from '@angular/core';

import { Icon } from './icon';

export interface MenuAction {
  id: string;
  label: string;
  danger?: boolean;
  disabled?: boolean;
}

/** A button that opens a menu of what can be done with something. */
@Component({
  selector: 'app-actions',
  imports: [CdkMenu, CdkMenuItem, CdkMenuTrigger, Icon],
  template: `
    <button
      type="button"
      class="btn btn-ghost btn-icon"
      [attr.aria-label]="label()"
      [cdkMenuTriggerFor]="menu"
    >
      <app-icon name="more" />
    </button>
    <ng-template #menu>
      <div cdkMenu class="menu">
        @for (action of actions(); track action.id) {
          <button
            type="button"
            cdkMenuItem
            class="menu-item"
            [class.text-danger]="action.danger"
            [cdkMenuItemDisabled]="action.disabled === true"
            (cdkMenuItemTriggered)="chosen.emit(action.id)"
          >
            {{ action.label }}
          </button>
        }
      </div>
    </ng-template>
  `,
})
export class Actions {
  readonly actions = input.required<MenuAction[]>();
  readonly label = input('Actions');
  readonly chosen = output<string>();
}
