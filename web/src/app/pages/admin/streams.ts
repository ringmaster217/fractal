import { DatePipe } from '@angular/common';
import { Component, computed, DestroyRef, inject, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { timestampDate } from '@bufbuild/protobuf/wkt';
import {
  ListPlaybackSessionsResponseSchema,
  type PlaybackSession,
  PlaybackSession_State as State,
  PlaybackSessionSchema,
  TerminatePlaybackSessionRequestSchema,
} from '@gen/fractal/v1/playback_session_pb';
import { ListUsersResponseSchema, type User } from '@gen/fractal/v1/user_pb';
import { firstValueFrom } from 'rxjs';

import { ApiClient, url } from '../../core/api/client';
import { decode } from '../../core/api/decode';
import { errorMessage } from '../../core/api/errors';
import { Events, type ServerEvent } from '../../core/events';
import { Dialogs } from '../../shared/dialog';
import {
  formatBitrate,
  formatBytes,
  formatTimecode,
  relativeTime,
  seconds,
} from '../../shared/format';
import { Progress } from '../../shared/progress';
import { StateTag } from '../../shared/state-tag';
import { Toasts } from '../../shared/toasts';
import { Loaded } from '../detail/resource';
import { StopDialog } from './stop-dialog';
import { displayNameOf } from './user-data';

/** The states of a session that still holds a stream. */
const LIVE = [State.STARTING, State.PLAYING, State.PAUSED, State.IDLE];

const newestFirst = (a: PlaybackSession, b: PlaybackSession) =>
  Number((b.startTime?.seconds ?? 0n) - (a.startTime?.seconds ?? 0n)) || a.id.localeCompare(b.id);

/** Who is watching what, right now. */
@Component({
  selector: 'app-streams',
  imports: [DatePipe, Progress, RouterLink, StateTag],
  templateUrl: './streams.html',
})
export class Streams {
  private readonly api = inject(ApiClient);
  private readonly dialogs = inject(Dialogs);
  private readonly toasts = inject(Toasts);

  protected readonly data = new Loaded<PlaybackSession[]>();
  private readonly users = signal(new Map<string, User>());

  protected readonly total = computed(() =>
    (this.data.value() ?? []).reduce((sum, s) => sum + Number(s.currentBitrateBps), 0),
  );

  protected readonly bytes = formatBytes;
  protected readonly bitrate = formatBitrate;
  protected readonly ago = relativeTime;

  constructor() {
    const stop = inject(Events).watch(['playbackSessions'], {
      resync: () => void this.load(),
      event: (event) => this.apply(event),
    });
    inject(DestroyRef).onDestroy(stop);
    void this.load();
    void this.loadUsers();
  }

  protected load(): Promise<void> {
    return this.data.load(async () => {
      const response = await this.api.get(
        ListPlaybackSessionsResponseSchema,
        '/v1/playbackSessions',
        { query: { pageSize: 500, filter: LIVE.map((s) => `state = ${State[s]}`).join(' OR ') } },
      );
      return response.playbackSessions;
    });
  }

  private async loadUsers(): Promise<void> {
    try {
      const response = await this.api.get(ListUsersResponseSchema, '/v1/users', {
        query: { pageSize: 500 },
      });
      this.users.set(new Map(response.users.map((u) => [u.id, u])));
    } catch (error) {
      this.toasts.show(errorMessage(error), 'error');
    }
  }

  private apply(event: ServerEvent): void {
    const id = event.resourceId!;
    // A termination says only why; the session is gone either way.
    const session =
      event.type === 'PLAYBACK_TERMINATED' || event.type === 'RESOURCE_DELETED'
        ? null
        : decode(PlaybackSessionSchema, event.payload!);
    if (session && !this.users().has(session.userId)) {
      void this.loadUsers();
    }
    this.data.value.update((list) => {
      if (!list) {
        return list;
      }
      const others = list.filter((s) => s.id !== id);
      return session && LIVE.includes(session.state)
        ? [...others, session].sort(newestFirst)
        : others;
    });
  }

  protected who(session: PlaybackSession): string {
    const user = this.users().get(session.userId);
    return user ? displayNameOf(user) : session.userId;
  }

  protected state(session: PlaybackSession): string {
    return State[session.state];
  }

  protected link(session: PlaybackSession): string[] | null {
    if (session.item.case === 'movieId') {
      return ['/movies', session.item.value];
    }
    return session.itemSummary?.tvShowId ? ['/tv', session.itemSummary.tvShowId] : null;
  }

  protected device(session: PlaybackSession): string {
    return session.deviceName || session.clientName || 'Unknown device';
  }

  protected percent(session: PlaybackSession): number | null {
    const duration = seconds(session.duration);
    return duration ? (seconds(session.position) / duration) * 100 : null;
  }

  protected position(session: PlaybackSession): string {
    return `${formatTimecode(seconds(session.position))} of ${formatTimecode(seconds(session.duration))}`;
  }

  protected started(session: PlaybackSession): Date | null {
    return session.startTime ? timestampDate(session.startTime) : null;
  }

  protected async stop(session: PlaybackSession): Promise<void> {
    const ref = this.dialogs.open<string, string>(
      StopDialog,
      `${this.who(session)} is watching ${session.itemSummary?.title} on ${this.device(session)}.`,
    );
    const message = await firstValueFrom(ref.closed);
    if (message === undefined) {
      return;
    }
    try {
      await this.api.post(
        PlaybackSessionSchema,
        url`/v1/playbackSessions/${session.id}:terminate`,
        { schema: TerminatePlaybackSessionRequestSchema, value: { message } },
      );
      this.data.value.update((list) => list?.filter((s) => s.id !== session.id) ?? null);
      this.toasts.show('Stopped.', 'success');
    } catch (error) {
      this.toasts.show(errorMessage(error), 'error');
      await this.load();
    }
  }
}
