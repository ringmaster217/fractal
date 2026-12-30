import { Component, inject, Injectable, signal } from '@angular/core';

import { Icon } from './icon';

export type ToastTone = 'info' | 'success' | 'error';

export interface Toast {
  id: number;
  message: string;
  tone: ToastTone;
}

const LIFETIME_MS = 5000;

/** Short messages about what just happened. Errors stay until dismissed. */
@Injectable({ providedIn: 'root' })
export class Toasts {
  readonly list = signal<Toast[]>([]);

  private next = 0;
  private readonly timers = new Map<number, ReturnType<typeof setTimeout>>();

  show(message: string, tone: ToastTone = 'info'): number {
    const id = ++this.next;
    this.list.update((list) => [...list, { id, message, tone }]);
    this.resume(id, tone);
    return id;
  }

  dismiss(id: number): void {
    this.hold(id);
    this.list.update((list) => list.filter((t) => t.id !== id));
  }

  /** Keeps a toast while it is being read. */
  hold(id: number): void {
    clearTimeout(this.timers.get(id));
    this.timers.delete(id);
  }

  resume(id: number, tone: ToastTone): void {
    if (tone !== 'error') {
      this.hold(id);
      this.timers.set(
        id,
        setTimeout(() => this.dismiss(id), LIFETIME_MS),
      );
    }
  }
}

@Component({
  selector: 'app-toasts',
  host: { class: 'fixed right-4 bottom-4 z-[1100] flex w-80 max-w-[calc(100vw-2rem)] flex-col' },
  template: `
    <div aria-live="polite" class="flex flex-col gap-2">
      @for (toast of toasts.list(); track toast.id) {
        <div
          class="card flex items-start gap-2 border-l-2 p-3 shadow-lg shadow-black/40"
          [class]="
            toast.tone === 'error'
              ? 'border-l-danger'
              : toast.tone === 'success'
                ? 'border-l-success'
                : 'border-l-accent'
          "
          [attr.role]="toast.tone === 'error' ? 'alert' : null"
          (mouseenter)="toasts.hold(toast.id)"
          (mouseleave)="toasts.resume(toast.id, toast.tone)"
          (focusin)="toasts.hold(toast.id)"
          (focusout)="toasts.resume(toast.id, toast.tone)"
        >
          <p class="flex-1">{{ toast.message }}</p>
          <button
            type="button"
            class="btn btn-ghost btn-icon size-5"
            aria-label="Dismiss"
            (click)="toasts.dismiss(toast.id)"
          >
            <app-icon name="close" [size]="12" />
          </button>
        </div>
      }
    </div>
  `,
  imports: [Icon],
})
export class ToastList {
  protected readonly toasts = inject(Toasts);
}
