import { Dialog, DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { type ComponentType } from '@angular/cdk/portal';
import { Component, inject, Injectable, input } from '@angular/core';
import { firstValueFrom } from 'rxjs';

import { Icon } from './icon';

let dialogs = 0;

/**
 * The frame of a dialog: a title, a close button, the content, and the content
 * marked "actions" along the bottom.
 */
@Component({
  selector: 'app-dialog-frame',
  imports: [Icon],
  host: { class: 'card flex max-h-[85dvh] flex-col bg-panel shadow-2xl shadow-black/60' },
  template: `
    <div class="flex items-center justify-between gap-4 border-b border-line px-4 py-3">
      <h2 class="text-sm font-semibold" [id]="titleId">{{ title() }}</h2>
      <button type="button" class="btn btn-ghost btn-icon" aria-label="Close" (click)="ref.close()">
        <app-icon name="close" [size]="14" />
      </button>
    </div>
    <div class="min-h-0 overflow-y-auto p-4"><ng-content /></div>
    <div class="flex justify-end gap-2 border-t border-line px-4 py-3 empty:hidden">
      <ng-content select="[actions]" />
    </div>
  `,
})
export class DialogFrame {
  protected readonly ref = inject(DialogRef);
  readonly title = input.required<string>();
  protected readonly titleId = `dialog-title-${++dialogs}`;

  constructor() {
    // Names the dialog for screen readers.
    const container = this.ref.containerInstance as unknown as {
      _addAriaLabelledBy?: (id: string) => void;
    };
    container._addAriaLabelledBy?.(this.titleId);
  }
}

export interface Confirmation {
  title: string;
  message: string;
  confirm: string;
  /** Deleting and the like. */
  danger?: boolean;
}

@Component({
  selector: 'app-confirm-dialog',
  imports: [DialogFrame],
  template: `
    <app-dialog-frame [title]="data.title">
      <p>{{ data.message }}</p>
      <ng-container actions>
        <button type="button" class="btn" (click)="ref.close(false)">Cancel</button>
        <button
          type="button"
          class="btn"
          [class]="data.danger ? 'btn-danger' : 'btn-primary'"
          (click)="ref.close(true)"
        >
          {{ data.confirm }}
        </button>
      </ng-container>
    </app-dialog-frame>
  `,
})
export class ConfirmDialog {
  protected readonly data = inject<Confirmation>(DIALOG_DATA);
  protected readonly ref = inject<DialogRef<boolean>>(DialogRef);
}

/**
 * Modal dialogs: focus stays inside, Escape closes, and focus returns to what
 * opened them.
 */
@Injectable({ providedIn: 'root' })
export class Dialogs {
  private readonly dialog = inject(Dialog);

  open<R, D = unknown, C = unknown>(
    component: ComponentType<C>,
    data?: D,
    width = '28rem',
    /** Keeps Escape and the backdrop from closing what must not be lost. */
    disableClose = false,
  ) {
    return this.dialog.open<R, D, C>(component, {
      data,
      width,
      disableClose,
      maxWidth: 'calc(100vw - 2rem)',
      ariaModal: true,
      autoFocus: 'first-tabbable',
      restoreFocus: true,
      backdropClass: 'dialog-backdrop',
    });
  }

  /** Asks before doing something that cannot be undone. */
  async confirm(confirmation: Confirmation): Promise<boolean> {
    const ref = this.open<boolean, Confirmation>(ConfirmDialog, confirmation);
    return (await firstValueFrom(ref.closed)) === true;
  }
}
