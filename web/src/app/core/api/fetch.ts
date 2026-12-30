import { InjectionToken } from '@angular/core';

export type Fetch = (path: string, init: RequestInit) => Promise<Response>;

/** The browser's fetch, which tests replace. */
export const FETCH = new InjectionToken<Fetch>('fetch', {
  providedIn: 'root',
  factory: () => (path, init) => fetch(path, init),
});
