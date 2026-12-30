import { inject, Injectable } from '@angular/core';
import { NavigationStart, Router } from '@angular/router';

const KEPT = 10;

/**
 * Lists as they were left, so that going back to one finds it where it was,
 * with what had been scrolled through still loaded.
 */
@Injectable({ providedIn: 'root' })
export class ListMemory {
  private readonly saved = new Map<string, unknown>();
  private back = false;

  constructor() {
    inject(Router).events.subscribe((event) => {
      if (event instanceof NavigationStart) {
        this.back = event.navigationTrigger === 'popstate';
      }
    });
  }

  save(url: string, state: unknown): void {
    this.saved.delete(url);
    this.saved.set(url, state);
    for (const old of [...this.saved.keys()].slice(0, -KEPT)) {
      this.saved.delete(old);
    }
  }

  /** What was saved for url, if the browser went back or forward to it. */
  recall<T>(url: string): T | undefined {
    return this.back ? (this.saved.get(url) as T | undefined) : undefined;
  }

  /** Lists are of one user's. */
  forget(): void {
    this.saved.clear();
  }
}
