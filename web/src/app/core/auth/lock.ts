import { InjectionToken } from '@angular/core';

/**
 * Runs one task at a time across the tabs of this origin. Refresh tokens work
 * once, and using one twice signs the user out (spec section 3.4), so only one
 * tab may refresh at a time.
 */
export interface Lock {
  run<T>(task: () => Promise<T>): Promise<T>;
}

/**
 * The best lock this browser offers. Web Locks need a secure context, which a
 * server reached over plain HTTP on a home network is not; IndexedDB
 * transactions are exclusive across tabs everywhere.
 */
export function createLock(name: string): Lock {
  if (typeof navigator !== 'undefined' && navigator.locks) {
    return { run: (task) => navigator.locks.request(name, task) };
  }
  if (typeof indexedDB !== 'undefined') {
    return new LeaseLock(name);
  }
  return new QueueLock();
}

/** A lock within one tab. */
export class QueueLock implements Lock {
  private last: Promise<unknown> = Promise.resolve();

  run<T>(task: () => Promise<T>): Promise<T> {
    const result = this.last.then(task);
    this.last = result.catch(() => undefined);
    return result;
  }
}

interface Lease {
  owner: string;
  expires: number;
}

const STORE = 'locks';

/**
 * A lease kept in IndexedDB. A tab that closes while holding it delays the
 * others until it expires.
 */
export class LeaseLock implements Lock {
  private readonly owner = Math.random().toString(36).slice(2);
  private readonly local = new QueueLock();
  private database?: Promise<IDBDatabase>;

  constructor(
    private readonly name: string,
    private readonly leaseMs = 30_000,
  ) {}

  run<T>(task: () => Promise<T>): Promise<T> {
    return this.local.run(async () => {
      while (!(await this.take())) {
        await new Promise((resolve) => setTimeout(resolve, 30 + Math.random() * 70));
      }
      try {
        return await task();
      } finally {
        await this.release();
      }
    });
  }

  private take(): Promise<boolean> {
    return this.change((lease, store) => {
      if (lease && lease.owner !== this.owner && lease.expires > Date.now()) {
        return false;
      }
      store.put({ owner: this.owner, expires: Date.now() + this.leaseMs }, this.name);
      return true;
    });
  }

  private release(): Promise<boolean> {
    return this.change((lease, store) => {
      if (lease?.owner === this.owner) {
        store.delete(this.name);
      }
      return true;
    });
  }

  /** Reads the lease and acts on it in one transaction. */
  private async change(
    act: (lease: Lease | undefined, store: IDBObjectStore) => boolean,
  ): Promise<boolean> {
    this.database ??= this.open();
    const transaction = (await this.database).transaction(STORE, 'readwrite');
    const store = transaction.objectStore(STORE);
    return new Promise((resolve, reject) => {
      let result = false;
      const read = store.get(this.name);
      read.onsuccess = () => (result = act(read.result as Lease | undefined, store));
      transaction.oncomplete = () => resolve(result);
      transaction.onerror = transaction.onabort = () => reject(transaction.error);
    });
  }

  private open(): Promise<IDBDatabase> {
    return new Promise((resolve, reject) => {
      const request = indexedDB.open('fractal', 1);
      request.onupgradeneeded = () => request.result.createObjectStore(STORE);
      request.onsuccess = () => resolve(request.result);
      request.onerror = () => reject(request.error);
    });
  }
}

export const AUTH_LOCK = new InjectionToken<Lock>('auth lock', {
  providedIn: 'root',
  factory: () => createLock('fractal.auth'),
});
