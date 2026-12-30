import { DestroyRef, effect, inject, signal, untracked } from '@angular/core';

import { ApiError, errorMessage } from '../../core/api/errors';
import { Events, type ServerEvent } from '../../core/events';
import { throttle } from '../library/live';

const AGAIN_AFTER_MS = 500;

/** What a page is about: loading, there, gone or not to be had. */
export class Loaded<T> {
  readonly value = signal<T | null>(null);
  readonly error = signal('');

  private asked = 0;

  /** Reads it. What was there before stays until the answer comes. */
  async load(
    read: () => Promise<T>,
    missing = 'This is no longer in your library.',
  ): Promise<void> {
    const asked = ++this.asked;
    try {
      const value = await read();
      if (asked === this.asked) {
        this.value.set(value);
        this.error.set('');
      }
    } catch (error) {
      if (asked !== this.asked) {
        return;
      }
      const gone = error instanceof ApiError && error.httpStatus === 404;
      // A passing failure leaves what was read on screen.
      if (gone || this.value() === null) {
        this.value.set(null);
        this.error.set(gone ? missing : errorMessage(error));
      }
    }
  }

  clear(): void {
    this.asked++;
    this.value.set(null);
    this.error.set('');
  }
}

/**
 * Reads again when something happens on the topics, which may change with what
 * the page shows. Call it while constructing the component.
 */
export function follow(
  topics: () => string[],
  reload: () => void,
  relevant: (event: ServerEvent) => boolean = () => true,
): void {
  const events = inject(Events);
  const again = throttle(reload, AGAIN_AFTER_MS, inject(DestroyRef));
  let watched = '';
  let stop: (() => void) | undefined;
  inject(DestroyRef).onDestroy(() => stop?.());
  effect(() => {
    const next = topics();
    const key = next.join(' ');
    untracked(() => {
      if (key !== watched) {
        watched = key;
        const previous = stop;
        stop = next.length
          ? events.watch(next, {
              resync: again,
              event: (event) => {
                if (relevant(event)) {
                  again();
                }
              },
            })
          : undefined;
        previous?.();
      }
    });
  });
}
