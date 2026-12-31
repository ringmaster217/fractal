// Runs the real binary.

import { type ChildProcess, spawn } from 'node:child_process';
import { existsSync, mkdirSync, openSync } from 'node:fs';
import { createServer, type AddressInfo } from 'node:net';
import { join, resolve } from 'node:path';
import { setTimeout as sleep } from 'node:timers/promises';

export const BINARY = resolve(
  process.env.FRACTAL_E2E_BINARY ?? join(import.meta.dirname, '../../bin/fractal'),
);

async function freePort(): Promise<number> {
  const server = createServer();
  await new Promise<void>((done) => server.listen(0, '127.0.0.1', done));
  const { port } = server.address() as AddressInfo;
  await new Promise((done) => server.close(done));
  return port;
}

export interface Server {
  url: string;
  pid: number;
  /** What it logged. */
  log: string;
  stop: () => Promise<void>;
}

/** Starts a server with its data and log in `dir`, and waits until it is ready. */
export async function startServer(dir: string, env: Record<string, string>): Promise<Server> {
  if (!existsSync(BINARY)) {
    throw new Error(`${BINARY} does not exist: run "make build" first`);
  }
  mkdirSync(dir, { recursive: true });
  const port = await freePort();
  const url = `http://127.0.0.1:${port}`;
  const log = join(dir, 'server.log');
  const out = openSync(log, 'a');
  // Nothing of the caller's own server configuration is passed on.
  const own = Object.entries(process.env).filter(([name]) => !name.startsWith('FRACTAL_'));
  const child: ChildProcess = spawn(BINARY, ['serve'], {
    stdio: ['ignore', out, out],
    env: {
      ...Object.fromEntries(own),
      FRACTAL_LISTEN: `127.0.0.1:${port}`,
      FRACTAL_DATA_DIR: join(dir, 'data'),
      // A build of a tagged commit checks for updates: not against GitHub here.
      FRACTAL_UPDATE_URL: 'http://127.0.0.1:1',
      ...env,
    },
  });
  const exited = new Promise<void>((done) => child.once('exit', () => done()));
  const stop = async () => {
    if (child.exitCode !== null || child.signalCode !== null) return;
    child.kill('SIGTERM');
    const timer = setTimeout(() => child.kill('SIGKILL'), 20_000);
    await exited;
    clearTimeout(timer);
  };

  for (let tries = 0; tries < 300; tries++) {
    if (child.exitCode !== null) break;
    const ready = await fetch(`${url}/readyz`).then(
      (r) => r.ok,
      () => false,
    );
    if (ready) return { url, pid: child.pid!, log, stop };
    await sleep(100);
  }
  await stop();
  throw new Error(`the server did not become ready: see ${log}`);
}
