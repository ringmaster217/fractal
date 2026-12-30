import 'fake-indexeddb/auto';

import { LeaseLock } from './lock';

describe('LeaseLock', () => {
  const later = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

  it('lets one tab in at a time', async () => {
    const first = new LeaseLock('turns');
    const second = new LeaseLock('turns');
    const order: string[] = [];
    const task = (name: string) => async () => {
      order.push(`${name} in`);
      await later(20);
      order.push(`${name} out`);
    };
    await Promise.all([first.run(task('a')), second.run(task('b'))]);
    expect(order[1]).toBe(order[0].replace('in', 'out'));
    expect(order[3]).toBe(order[2].replace('in', 'out'));
  });

  it('frees itself after a task that fails', async () => {
    const lock = new LeaseLock('failing');
    await expect(lock.run(() => Promise.reject(new Error('no')))).rejects.toThrow('no');
    await expect(new LeaseLock('failing').run(async () => 'ran')).resolves.toBe('ran');
  });

  it('takes over a lease that its holder never gave up', async () => {
    const gone = new LeaseLock('abandoned', 50);
    // A tab that closes mid-task releases nothing.
    void gone.run(() => new Promise<never>(() => undefined));
    await later(10);
    await expect(new LeaseLock('abandoned').run(async () => 'ran')).resolves.toBe('ran');
  });
});
