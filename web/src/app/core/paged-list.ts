import { signal } from '@angular/core';

import { errorMessage } from './api/errors';

export interface Page<T> {
  items: T[];
  nextPageToken: string;
  totalSize?: number;
}

export interface PagedSnapshot<T> {
  items: T[];
  total: number | null;
  next: string;
  done: boolean;
}

type Fetch<T> = (pageToken: string, signal: AbortSignal) => Promise<Page<T>>;

/** A list read page by page, for scrolling through. */
export class PagedList<T extends { id: string }> {
  readonly items = signal<T[]>([]);
  /** How many there are in all, once the first page says. */
  readonly total = signal<number | null>(null);
  readonly loading = signal(false);
  readonly error = signal('');

  private next = '';
  private done = false;
  private abort = new AbortController();

  constructor(private readonly fetch: Fetch<T>) {}

  get complete(): boolean {
    return this.done;
  }

  /** Reads the next page, if there is one and it is not already on its way. */
  async more(): Promise<void> {
    if (this.done || this.loading()) {
      return;
    }
    const { signal } = this.abort;
    this.loading.set(true);
    this.error.set('');
    try {
      const page = await this.fetch(this.next, signal);
      if (signal.aborted) {
        return;
      }
      this.items.update((items) => merge(items, page.items));
      this.total.set(page.totalSize ?? null);
      this.next = page.nextPageToken;
      this.done = !page.nextPageToken;
    } catch (error) {
      if (!signal.aborted) {
        this.error.set(errorMessage(error));
      }
    } finally {
      if (!signal.aborted) {
        this.loading.set(false);
      }
    }
  }

  /**
   * Reads again as much as was read, and swaps it in at once, so that what is
   * on screen stays while it happens.
   */
  async refresh(): Promise<void> {
    this.cancel();
    const { signal } = this.abort;
    const wanted = this.items().length;
    let items: T[] = [];
    let token = '';
    try {
      let page: Page<T>;
      do {
        page = await this.fetch(token, signal);
        items = merge(items, page.items);
        token = page.nextPageToken;
      } while (token && items.length < wanted && !signal.aborted);
      if (!signal.aborted) {
        this.items.set(items);
        this.total.set(page.totalSize ?? null);
        this.next = token;
        this.done = !token;
        this.error.set('');
      }
    } catch (error) {
      if (!signal.aborted && !this.items().length) {
        this.error.set(errorMessage(error));
      }
    }
  }

  replace(id: string, change: (item: T) => T): void {
    this.items.update((items) => items.map((item) => (item.id === id ? change(item) : item)));
  }

  remove(id: string): void {
    const before = this.items().length;
    this.items.update((items) => items.filter((item) => item.id !== id));
    if (this.items().length < before) {
      this.total.update((total) => (total === null ? null : total - 1));
    }
  }

  cancel(): void {
    this.abort.abort();
    this.abort = new AbortController();
    this.loading.set(false);
  }

  snapshot(): PagedSnapshot<T> {
    return { items: this.items(), total: this.total(), next: this.next, done: this.done };
  }

  restore(snapshot: PagedSnapshot<T>): void {
    this.items.set(snapshot.items);
    this.total.set(snapshot.total);
    this.next = snapshot.next;
    this.done = snapshot.done;
  }
}

/** Appends, leaving out what is already there: a list may move while paged. */
function merge<T extends { id: string }>(have: T[], more: T[]): T[] {
  const ids = new Set(have.map((item) => item.id));
  return [...have, ...more.filter((item) => !ids.has(item.id))];
}
