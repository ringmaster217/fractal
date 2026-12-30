import { effect, inject, Injectable, InjectionToken, signal, untracked } from '@angular/core';
import { type JsonValue } from '@bufbuild/protobuf';
import { CreateEventTicketResponseSchema } from '@gen/fractal/v1/events_pb';

import { ApiClient } from './api/client';
import { Tokens } from './auth/tokens';

/** A frame the server pushes (spec section 11.3). */
export interface ServerEvent {
  sequence: string;
  time: string;
  topic: string;
  /** The name of an Event.Type, such as RESOURCE_UPDATED. */
  type: string;
  resourceType?: string;
  resourceId?: string;
  payload?: JsonValue;
}

export interface EventSink {
  event: (event: ServerEvent) => void;
  /** Events were missed: read again what the events keep up to date. */
  resync?: () => void;
}

export type SocketFactory = (url: string) => WebSocket;

export const WEB_SOCKET = new InjectionToken<SocketFactory>('web socket', {
  providedIn: 'root',
  factory: () => (url) => new WebSocket(url),
});

const FIRST_RETRY_MS = 1000;
const LAST_RETRY_MS = 60_000;
/** The server beats every 30s; this long without a word and it is gone. */
const SILENCE_MS = 75_000;
/** A socket with no one listening is kept this long, for the next page. */
const LINGER_MS = 5000;

interface Watcher {
  topics: string[];
  sink: EventSink;
}

/**
 * One WebSocket for the whole app (spec section 11). Pages watch topics; the
 * socket opens when there is something to watch, reconnects when it drops,
 * resumes from the last event seen, and tells watchers to read again when
 * events were lost.
 */
@Injectable({ providedIn: 'root' })
export class Events {
  private readonly api = inject(ApiClient);
  private readonly tokens = inject(Tokens);
  private readonly open = inject(WEB_SOCKET);

  /** Whether events are arriving. */
  readonly connected = signal(false);

  private readonly watchers = new Set<Watcher>();
  private socket?: WebSocket;
  /** The topics the socket was told of. */
  private told = new Set<string>();
  private connecting = false;
  private lastSequence = '';
  private attempts = 0;
  /** Something may have happened that no replay will bring. */
  private missed = false;
  private retry?: ReturnType<typeof setTimeout>;
  private silence?: ReturnType<typeof setTimeout>;
  private linger?: ReturnType<typeof setTimeout>;
  private generation = 0;

  constructor() {
    let user = this.tokens.credentials()?.userId;
    effect(() => {
      const next = this.tokens.credentials()?.userId;
      untracked(() => {
        if (next !== user) {
          user = next;
          // Sequences and permissions belong to the user.
          this.drop();
          this.lastSequence = '';
          this.ensure();
        }
      });
    });
    window.addEventListener('online', () => {
      if (!this.socket && this.watchers.size) {
        clearTimeout(this.retry);
        this.retry = undefined;
        this.ensure();
      }
    });
  }

  /** Watches topics until the function returned is called. */
  watch(topics: string[], sink: EventSink): () => void {
    const watcher = { topics, sink };
    this.watchers.add(watcher);
    clearTimeout(this.linger);
    this.ensure();
    this.subscribe();
    return () => {
      if (!this.watchers.delete(watcher)) {
        return;
      }
      this.subscribe();
      if (!this.watchers.size) {
        this.linger = setTimeout(() => {
          this.drop();
          // Whoever comes next starts afresh.
          this.lastSequence = '';
          this.missed = false;
        }, LINGER_MS);
      }
    };
  }

  private wanted(): Set<string> {
    return new Set([...this.watchers].flatMap((w) => w.topics));
  }

  /** Connects, if there is a reason to and nothing else is doing it. */
  private ensure(): void {
    if (this.socket || this.connecting || this.retry || !this.watchers.size) {
      return;
    }
    if (this.tokens.credentials()) {
      void this.connect();
    }
  }

  private async connect(): Promise<void> {
    this.connecting = true;
    const generation = this.generation;
    let ticket: string;
    try {
      ({ ticket } = await this.api.post(
        CreateEventTicketResponseSchema,
        '/v1/events:createTicket',
      ));
    } catch {
      if (generation === this.generation) {
        this.connecting = false;
        this.missed = true;
        this.later();
      }
      return;
    }
    if (generation !== this.generation) {
      return;
    }
    this.connecting = false;

    const topics = this.wanted();
    const query = new URLSearchParams({ ticket, topics: [...topics].join(',') });
    if (this.lastSequence) {
      query.set('lastSequence', this.lastSequence);
    }
    const scheme = location.protocol === 'https:' ? 'wss:' : 'ws:';
    const socket = this.open(`${scheme}//${location.host}/v1/events:subscribe?${query}`);
    const resumed = this.lastSequence !== '';
    this.socket = socket;
    this.told = topics;

    socket.onopen = () => {
      if (this.socket !== socket) {
        return;
      }
      this.connected.set(true);
      this.attempts = 0;
      this.heard();
      // Watchers may have come and gone while it opened.
      this.subscribe();
      if (this.missed && !resumed) {
        this.resync();
      }
      this.missed = false;
    };
    socket.onmessage = (message) => {
      if (this.socket === socket) {
        this.heard();
        this.receive(message.data as string);
      }
    };
    socket.onclose = () => {
      if (this.socket === socket) {
        this.lost();
      }
    };
  }

  private receive(data: string): void {
    let event: ServerEvent;
    try {
      event = JSON.parse(data) as ServerEvent;
    } catch {
      return;
    }
    this.lastSequence = event.sequence;
    switch (event.type) {
      case 'HEARTBEAT':
      case 'ACK':
      case 'SERVER_SHUTDOWN':
        return;
      case 'ERROR':
        console.warn('event subscription refused', event.payload);
        return;
      case 'EVENTS_DROPPED':
        this.resync();
        return;
    }
    // An event comes once, under the most particular of the topics subscribed
    // to that it belongs to: a watcher of "transcodeJobs" also gets what came
    // as "transcodeJobs/{id}" because someone else watches that job.
    for (const watcher of this.watchers) {
      if (watcher.topics.some((t) => event.topic === t || event.topic.startsWith(`${t}/`))) {
        watcher.sink.event(event);
      }
    }
  }

  /** Brings the socket's subscriptions in line with what is watched. */
  private subscribe(): void {
    const socket = this.socket;
    if (!socket || socket.readyState !== WebSocket.OPEN) {
      return;
    }
    const wanted = this.wanted();
    const add = [...wanted].filter((t) => !this.told.has(t));
    const remove = [...this.told].filter((t) => !wanted.has(t));
    if (add.length) {
      socket.send(JSON.stringify({ action: 'subscribe', topics: add }));
    }
    if (remove.length) {
      socket.send(JSON.stringify({ action: 'unsubscribe', topics: remove }));
    }
    this.told = wanted;
  }

  private resync(): void {
    for (const watcher of this.watchers) {
      watcher.sink.resync?.();
    }
  }

  private heard(): void {
    clearTimeout(this.silence);
    this.silence = setTimeout(() => {
      // A dead connection may take long to report its close: do not wait.
      this.socket?.close();
      this.lost();
    }, SILENCE_MS);
  }

  private lost(): void {
    const opened = this.connected();
    this.socket = undefined;
    this.connected.set(false);
    clearTimeout(this.silence);
    // Without a sequence to resume from, or if it never opened, events between
    // now and the next connection are gone.
    if (!this.lastSequence || !opened) {
      this.missed = true;
    }
    this.later();
  }

  /** Tries again, waiting longer each time, with jitter. */
  private later(): void {
    if (!this.watchers.size) {
      return;
    }
    const delay = Math.min(LAST_RETRY_MS, FIRST_RETRY_MS * 2 ** this.attempts++);
    clearTimeout(this.retry);
    this.retry = setTimeout(
      () => {
        this.retry = undefined;
        this.ensure();
      },
      delay * (0.75 + Math.random() * 0.25),
    );
  }

  /** Closes the socket and forgets any attempt under way. */
  private drop(): void {
    this.generation++;
    this.connecting = false;
    clearTimeout(this.retry);
    this.retry = undefined;
    clearTimeout(this.silence);
    const socket = this.socket;
    this.socket = undefined;
    this.connected.set(false);
    this.attempts = 0;
    socket?.close();
  }
}
