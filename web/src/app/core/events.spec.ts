import { TestBed } from '@angular/core/testing';
import { vi } from 'vitest';

import { error, FakeServer } from '../../testing/server';
import { Tokens } from './auth/tokens';
import { Events, type ServerEvent, WEB_SOCKET } from './events';

class FakeSocket {
  readyState: number = WebSocket.CONNECTING;
  onopen?: () => void;
  onmessage?: (message: { data: string }) => void;
  onclose?: () => void;
  readonly sent: unknown[] = [];

  constructor(readonly url: string) {}

  get query(): URLSearchParams {
    return new URL(this.url).searchParams;
  }

  accept(): void {
    this.readyState = WebSocket.OPEN;
    this.onopen?.();
  }

  frame(sequence: number, type: string, topic = 'system', payload?: unknown): void {
    this.onmessage?.({
      data: JSON.stringify({ sequence: String(sequence), type, topic, payload }),
    });
  }

  send(data: string): void {
    this.sent.push(JSON.parse(data));
  }

  close(): void {
    this.readyState = WebSocket.CLOSED;
  }

  /** As the network does it. */
  drop(): void {
    this.close();
    this.onclose?.();
  }
}

describe('Events', () => {
  let server: FakeServer;
  let sockets: FakeSocket[];
  let events: Events;
  let seen: ServerEvent[];
  let resyncs: number;

  const sink = {
    event: (e: ServerEvent) => seen.push(e),
    resync: () => resyncs++,
  };
  const wait = (ms = 0) => vi.advanceTimersByTimeAsync(ms);
  const socket = () => sockets[sockets.length - 1];

  beforeEach(() => {
    vi.useFakeTimers();
    let tickets = 0;
    server = new FakeServer()
      .signedIn()
      .on('POST /v1/events:createTicket', () => ({ body: { ticket: `et_${++tickets}` } }));
    sockets = [];
    seen = [];
    resyncs = 0;
    TestBed.configureTestingModule({
      providers: [
        server.providers(),
        {
          provide: WEB_SOCKET,
          useValue: (url: string) => {
            sockets.push(new FakeSocket(url));
            return socket() as unknown as WebSocket;
          },
        },
      ],
    });
    events = TestBed.inject(Events);
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('connects with a ticket and hands each event to those watching its topic', async () => {
    events.watch(['libraries'], sink);
    await wait();
    expect(socket().url).toMatch(/^ws:\/\/.+\/v1\/events:subscribe\?/);
    expect(socket().query.get('ticket')).toBe('et_1');
    expect(socket().query.get('topics')).toBe('libraries');
    expect(socket().query.has('lastSequence')).toBe(false);

    socket().accept();
    expect(events.connected()).toBe(true);
    const stop = events.watch(['transcodeJobs'], { event: () => undefined });
    expect(socket().sent).toEqual([{ action: 'subscribe', topics: ['transcodeJobs'] }]);
    stop();
    expect(socket().sent[1]).toEqual({ action: 'unsubscribe', topics: ['transcodeJobs'] });

    socket().frame(1, 'ACK');
    socket().frame(2, 'RESOURCE_UPDATED', 'libraries', { id: 'films' });
    socket().frame(3, 'RESOURCE_UPDATED', 'workers', {});
    socket().frame(4, 'HEARTBEAT');
    expect(seen.map((e) => e.sequence)).toEqual(['2']);
    expect(resyncs).toBe(0);
  });

  it('recovers from a dropped connection, resuming where it was', async () => {
    events.watch(['libraries'], sink);
    await wait();
    socket().accept();
    socket().frame(7, 'RESOURCE_UPDATED', 'libraries', {});
    socket().drop();
    expect(events.connected()).toBe(false);

    await wait(1000);
    expect(sockets).toHaveLength(2);
    expect(socket().query.get('ticket')).toBe('et_2');
    expect(socket().query.get('lastSequence')).toBe('7');
    socket().accept();
    socket().frame(8, 'RESOURCE_UPDATED', 'libraries', {});
    expect(seen.map((e) => e.sequence)).toEqual(['7', '8']);
    // The server replays what was missed, so there is nothing to read again.
    expect(resyncs).toBe(0);
  });

  it('reads again when the sequence has expired', async () => {
    events.watch(['libraries'], sink);
    await wait();
    socket().accept();
    socket().frame(7, 'ACK');
    socket().drop();
    await wait(1000);
    socket().accept();
    socket().frame(3, 'EVENTS_DROPPED', 'system', { reason: 'SEQUENCE_EXPIRED' });
    expect(resyncs).toBe(1);
    socket().drop();
    await wait(1000);
    // The server's counting is followed, even backwards.
    expect(socket().query.get('lastSequence')).toBe('3');
  });

  it('waits longer between attempts, and reads again once back', async () => {
    // The shortest the jitter allows: three quarters of each delay.
    vi.spyOn(Math, 'random').mockReturnValue(0);
    let up = false;
    server.on('POST /v1/events:createTicket', () =>
      up
        ? { body: { ticket: 'et_9' } }
        : { status: 503, body: error(503, 'UNAVAILABLE', 'starting') },
    );
    events.watch(['libraries'], sink);
    await wait();
    const tried = () => server.called('POST /v1/events:createTicket').length;
    expect(tried()).toBe(1);
    await wait(750);
    expect(tried()).toBe(2);
    await wait(1400);
    expect(tried()).toBe(2);
    await wait(100);
    expect(tried()).toBe(3);
    await wait(10 * 60_000);
    // Never more than a minute apart.
    expect(tried()).toBeGreaterThan(12);

    up = true;
    await wait(60_000);
    socket().accept();
    expect(resyncs).toBe(1);
  });

  it('gives up on a connection that has gone silent', async () => {
    events.watch(['libraries'], sink);
    await wait();
    socket().accept();
    socket().frame(1, 'ACK');
    await wait(70_000);
    socket().frame(2, 'HEARTBEAT');
    await wait(70_000);
    expect(sockets).toHaveLength(1);
    await wait(10_000);
    expect(sockets).toHaveLength(2);
    expect(sockets[0].readyState).toBe(WebSocket.CLOSED);
  });

  it('closes when no one is watching, and when the user signs out', async () => {
    const stop = events.watch(['libraries'], sink);
    await wait();
    socket().accept();
    stop();
    await wait(1000);
    expect(socket().readyState).toBe(WebSocket.OPEN);
    await wait(5000);
    expect(socket().readyState).toBe(WebSocket.CLOSED);
    await wait(60_000);
    expect(sockets).toHaveLength(1);

    events.watch(['libraries'], sink);
    await wait();
    socket().accept();
    server.on('POST /v1/auth:signOut', { body: {} });
    await TestBed.inject(Tokens).signOut(async () => undefined);
    TestBed.tick();
    expect(socket().readyState).toBe(WebSocket.CLOSED);
    await wait(60_000);
    expect(sockets).toHaveLength(2);
  });
});
