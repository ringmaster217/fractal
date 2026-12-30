import { computed, inject, Injectable, signal } from '@angular/core';

import { Auth } from './auth/auth';
import { STORAGE } from './auth/tokens';

const KEPT = 8;
const KEY = 'fractal.searches';

/** What each user of this browser has searched for lately. */
@Injectable({ providedIn: 'root' })
export class RecentSearches {
  private readonly storage = inject(STORAGE);
  private readonly auth = inject(Auth);
  private readonly changed = signal(0);

  readonly list = computed<string[]>(() => {
    this.changed();
    const key = this.key();
    try {
      const saved: unknown = JSON.parse((key && this.storage.getItem(key)) || '[]');
      return Array.isArray(saved) ? saved.filter((s) => typeof s === 'string') : [];
    } catch {
      return [];
    }
  });

  add(query: string): void {
    const text = query.trim();
    const same = (other: string) => other.toLowerCase() === text.toLowerCase();
    if (text) {
      this.save([text, ...this.list().filter((s) => !same(s))].slice(0, KEPT));
    }
  }

  clear(): void {
    this.save([]);
  }

  private key(): string {
    const id = this.auth.user()?.id;
    return id ? `${KEY}.${id}` : '';
  }

  private save(list: string[]): void {
    const key = this.key();
    if (key) {
      this.storage.setItem(key, JSON.stringify(list));
      this.changed.update((n) => n + 1);
    }
  }
}
