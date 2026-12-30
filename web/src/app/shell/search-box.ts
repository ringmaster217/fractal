import {
  Component,
  computed,
  DestroyRef,
  type ElementRef,
  inject,
  signal,
  viewChild,
} from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { NavigationEnd, Router } from '@angular/router';
import { create } from '@bufbuild/protobuf';
import { ImageSchema } from '@gen/fractal/v1/image_pb';
import {
  SearchResult_ResultType as Type,
  type SearchSuggestion,
  SearchSuggestResponseSchema,
} from '@gen/fractal/v1/search_pb';
import { filter } from 'rxjs';

import { ApiClient } from '../core/api/client';
import { RecentSearches } from '../core/recent-searches';
import { Player } from '../player/player';
import { Icon } from '../shared/icon';
import { AppImage } from '../shared/image';
import { resultLink, TYPE_NAMES } from '../pages/search/results';

/** How long the typing has to pause before the server is asked. */
export const SUGGEST_AFTER_MS = 120;

/** The search box of the top bar, which suggests as it is typed in. */
@Component({
  selector: 'app-search-box',
  imports: [AppImage, Icon],
  host: {
    class: 'relative block w-full max-w-80',
    '(document:keydown./)': 'shortcut($event)',
  },
  template: `
    <div class="relative">
      <span class="pointer-events-none absolute inset-y-0 left-2.5 flex items-center text-muted">
        <app-icon name="search" [size]="13" />
      </span>
      <input
        #box
        type="search"
        class="input py-1 pl-8 text-xs"
        role="combobox"
        aria-label="Search"
        aria-autocomplete="list"
        aria-controls="search-suggestions"
        [attr.aria-expanded]="open()"
        [attr.aria-activedescendant]="active() < 0 ? null : 'suggestion-' + active()"
        placeholder="Search…"
        autocomplete="off"
        spellcheck="false"
        maxlength="500"
        [value]="text()"
        (input)="typed($event)"
        (keydown)="key($event)"
        (focus)="focused.set(true)"
        (blur)="focused.set(false)"
      />
      @if (!text()) {
        <kbd
          class="pointer-events-none absolute inset-y-0 right-2.5 my-auto h-4 rounded-sm border border-line px-1 text-[10px] leading-3.5 text-muted"
          >/</kbd
        >
      }
    </div>
    <ul
      id="search-suggestions"
      role="listbox"
      aria-label="Suggestions"
      class="menu absolute inset-x-0 top-full z-30 mt-1 max-h-[70dvh] overflow-y-auto"
      [class.hidden]="!open()"
    >
      @for (s of suggestions(); track s.type + ':' + s.tvShowId + ':' + s.id; let i = $index) {
        <!-- The keys are the input's, which keeps the focus. -->
        <!-- eslint-disable-next-line @angular-eslint/template/click-events-have-key-events, @angular-eslint/template/interactive-supports-focus -->
        <li
          role="option"
          class="menu-item cursor-pointer"
          [id]="'suggestion-' + i"
          [class.bg-card-hover]="i === active()"
          [attr.aria-selected]="i === active()"
          (mousedown)="$event.preventDefault()"
          (mousemove)="active.set(i)"
          (click)="choose(s)"
        >
          <app-image
            class="h-9 w-6 shrink-0 rounded-sm bg-panel"
            [image]="picture(s)"
            alt=""
            [width]="24"
          />
          <span class="min-w-0 flex-1">
            <span class="block truncate">{{ s.text }}</span>
            <span class="block truncate text-[11px] text-muted">
              {{ kind(s) }}{{ s.subtitle ? ' · ' + s.subtitle : '' }}
            </span>
          </span>
        </li>
      }
    </ul>
    <p class="sr-only" role="status">
      {{ open() ? suggestions().length + ' suggestions' : '' }}
    </p>
  `,
})
export class SearchBox {
  private readonly api = inject(ApiClient);
  private readonly router = inject(Router);
  private readonly recent = inject(RecentSearches);
  private readonly player = inject(Player);
  private readonly box = viewChild.required<ElementRef<HTMLInputElement>>('box');

  protected readonly text = signal('');
  protected readonly suggestions = signal<SearchSuggestion[]>([]);
  protected readonly focused = signal(false);
  /** The suggestion the arrow keys are on, or -1 for the words typed. */
  protected readonly active = signal(-1);
  private readonly closed = signal(false);
  protected readonly open = computed(
    () => this.focused() && !this.closed() && this.suggestions().length > 0,
  );

  private timer?: ReturnType<typeof setTimeout>;
  /** Of the question in flight: a newer one takes its place. */
  private asking?: AbortController;

  constructor() {
    const destroy = inject(DestroyRef);
    destroy.onDestroy(() => this.forget());
    this.router.events
      .pipe(
        filter((e) => e instanceof NavigationEnd),
        takeUntilDestroyed(destroy),
      )
      .subscribe(() => this.arrived());
    queueMicrotask(() => this.arrived());
  }

  /** Shows what was searched for on the results page, and nothing elsewhere. */
  private arrived(): void {
    const url = this.router.parseUrl(this.router.url);
    const searching = url.root.children['primary']?.segments[0]?.path === 'search';
    this.forget();
    this.closed.set(true);
    this.text.set(searching ? (url.queryParams['q'] ?? '') : '');
    if (searching && !this.text()) {
      this.box().nativeElement.focus();
    }
  }

  private forget(): void {
    clearTimeout(this.timer);
    this.asking?.abort();
    this.suggestions.set([]);
    this.active.set(-1);
  }

  protected typed(event: Event): void {
    this.text.set((event.target as HTMLInputElement).value);
    this.closed.set(false);
    this.active.set(-1);
    clearTimeout(this.timer);
    this.asking?.abort();
    const query = this.text().trim();
    if (!query) {
      this.suggestions.set([]);
      return;
    }
    this.timer = setTimeout(() => void this.ask(query), SUGGEST_AFTER_MS);
  }

  private async ask(query: string): Promise<void> {
    const asking = (this.asking = new AbortController());
    try {
      const { suggestions } = await this.api.get(SearchSuggestResponseSchema, '/v1:searchSuggest', {
        query: { query },
        signal: asking.signal,
      });
      // An answer to what is no longer typed is of no use.
      if (!asking.signal.aborted) {
        this.suggestions.set(suggestions);
        this.active.set(-1);
      }
    } catch {
      if (!asking.signal.aborted) {
        this.suggestions.set([]);
      }
    }
  }

  protected key(event: KeyboardEvent): void {
    const count = this.suggestions().length;
    switch (event.key) {
      case 'ArrowDown':
      case 'ArrowUp': {
        event.preventDefault();
        this.closed.set(false);
        if (count) {
          // Round through the suggestions and the words themselves.
          const step = event.key === 'ArrowDown' ? 1 : -1;
          this.active.set(((this.active() + 1 + step + count + 1) % (count + 1)) - 1);
          document.getElementById(`suggestion-${this.active()}`)?.scrollIntoView?.({
            block: 'nearest',
          });
        }
        break;
      }
      case 'Enter': {
        event.preventDefault();
        const chosen = this.open() ? this.suggestions()[this.active()] : undefined;
        if (chosen) {
          this.choose(chosen);
        } else {
          this.search();
        }
        break;
      }
      case 'Escape':
        event.preventDefault();
        event.stopPropagation();
        if (this.open()) {
          this.closed.set(true);
        } else if (this.text()) {
          // At once, so that what is typed next does not follow the old.
          this.box().nativeElement.value = '';
          this.text.set('');
          this.forget();
        } else {
          this.box().nativeElement.blur();
        }
        break;
    }
  }

  private search(): void {
    const q = this.text().trim();
    if (q) {
      this.forget();
      this.recent.add(q);
      void this.router.navigate(['/search'], { queryParams: { q } });
    }
  }

  protected choose(suggestion: SearchSuggestion): void {
    this.recent.add(this.text());
    this.forget();
    this.box().nativeElement.blur();
    const { link, queryParams } = resultLink(suggestion.type, suggestion.id, suggestion.tvShowId);
    void this.router.navigate(link, { queryParams });
  }

  protected shortcut(event: Event): void {
    const target = event.target as HTMLElement;
    // Not from under the player or a dialog, nor while something is typed in.
    if (
      this.player.full() ||
      event.defaultPrevented ||
      (event as KeyboardEvent).ctrlKey ||
      (event as KeyboardEvent).metaKey ||
      target.isContentEditable ||
      target.closest?.('input, textarea, select, .cdk-overlay-container')
    ) {
      return;
    }
    event.preventDefault();
    this.box().nativeElement.focus();
    this.box().nativeElement.select();
  }

  protected picture(suggestion: SearchSuggestion) {
    return suggestion.imagePath ? create(ImageSchema, { path: suggestion.imagePath }) : undefined;
  }

  protected kind(suggestion: SearchSuggestion): string {
    return TYPE_NAMES[suggestion.type as Type].one;
  }
}
