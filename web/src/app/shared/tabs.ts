import { Component, ElementRef, inject, input, model } from '@angular/core';

export interface Tab {
  id: string;
  label: string;
}

let lists = 0;

/**
 * A tab list. The arrow keys, Home and End choose a tab. The panel shown for it
 * takes its id from panelId and is labelled by tabId.
 */
@Component({
  selector: 'app-tabs',
  template: `
    <div role="tablist" class="flex gap-1 border-b border-line" [attr.aria-label]="label()">
      @for (tab of tabs(); track tab.id) {
        <button
          type="button"
          role="tab"
          class="-mb-px border-b-2 px-3 py-2 text-xs"
          [class]="
            tab.id === selected()
              ? 'border-accent font-semibold text-accent-fg'
              : 'border-transparent text-muted hover:text-fg'
          "
          [id]="tabId(tab.id)"
          [attr.aria-selected]="tab.id === selected()"
          [attr.aria-controls]="tab.id === selected() ? panelId(tab.id) : null"
          [attr.tabindex]="tab.id === selected() ? 0 : -1"
          (click)="selected.set(tab.id)"
          (keydown)="key($event)"
        >
          {{ tab.label }}
        </button>
      }
    </div>
  `,
})
export class Tabs {
  private readonly element = inject<ElementRef<HTMLElement>>(ElementRef);
  private readonly prefix = `tabs-${++lists}`;

  readonly tabs = input.required<Tab[]>();
  readonly selected = model.required<string>();
  readonly label = input.required<string>();

  tabId(id: string): string {
    return `${this.prefix}-tab-${id}`;
  }

  panelId(id: string): string {
    return `${this.prefix}-panel-${id}`;
  }

  protected key(event: KeyboardEvent): void {
    const tabs = this.tabs();
    const current = tabs.findIndex((t) => t.id === this.selected());
    const next = {
      ArrowRight: (current + 1) % tabs.length,
      ArrowLeft: (current - 1 + tabs.length) % tabs.length,
      Home: 0,
      End: tabs.length - 1,
    }[event.key];
    if (next === undefined) {
      return;
    }
    event.preventDefault();
    this.selected.set(tabs[next].id);
    this.element.nativeElement.querySelectorAll<HTMLElement>('[role=tab]')[next].focus();
  }
}
