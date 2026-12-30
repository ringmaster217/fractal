import { DatePipe } from '@angular/common';
import { Component, DestroyRef, inject } from '@angular/core';
import { Router } from '@angular/router';
import { type Timestamp, timestampDate } from '@bufbuild/protobuf/wkt';
import {
  ListPlaybackSessionsResponseSchema,
  type PlaybackSession,
  PlaybackSession_State as State,
  PlaybackSessionSchema,
  TerminatePlaybackSessionRequestSchema,
} from '@gen/fractal/v1/playback_session_pb';
import { ListSessionsResponseSchema, type Session } from '@gen/fractal/v1/user_pb';

import { ApiClient, url } from '../../core/api/client';
import { errorMessage } from '../../core/api/errors';
import { Auth } from '../../core/auth/auth';
import { Events } from '../../core/events';
import { Dialogs } from '../../shared/dialog';
import { formatTimecode, relativeTime, seconds } from '../../shared/format';
import { StateTag } from '../../shared/state-tag';
import { Toasts } from '../../shared/toasts';
import { Loaded } from '../detail/resource';

const LIVE = [State.STARTING, State.PLAYING, State.PAUSED, State.IDLE];

/** Where one is signed in, and what is playing there. */
@Component({
  selector: 'app-account-devices',
  imports: [DatePipe, StateTag],
  template: `
    <div class="flex flex-col gap-6">
      <section aria-labelledby="streams-heading">
        <h2 id="streams-heading" class="group-label mb-2">Your streams</h2>
        @if (streams.value(); as list) {
          <ul class="card divide-y divide-line">
            @for (s of list; track s.id) {
              <li class="flex flex-wrap items-center gap-3 p-3 text-xs" data-testid="stream">
                <div class="mr-auto">
                  <p class="font-medium">{{ s.itemSummary?.title }}</p>
                  <p class="text-[11px] text-muted">
                    {{ s.deviceName || s.clientName }} · {{ position(s) }}
                  </p>
                </div>
                <app-state-tag [state]="state(s)" />
                <button
                  type="button"
                  class="btn"
                  [attr.aria-label]="'Stop ' + s.itemSummary?.title"
                  (click)="stop(s)"
                >
                  Stop
                </button>
              </li>
            } @empty {
              <li class="p-3 text-xs text-muted">Nothing is playing.</li>
            }
          </ul>
        } @else if (streams.error()) {
          <p class="field-error" role="alert">{{ streams.error() }}</p>
        } @else {
          <p class="text-muted" role="status">Loading…</p>
        }
      </section>

      <section aria-labelledby="sessions-heading">
        <h2 id="sessions-heading" class="group-label mb-2">Signed-in devices</h2>
        @if (sessions.value(); as list) {
          <ul class="card divide-y divide-line">
            @for (s of list; track s.id) {
              <li class="flex flex-wrap items-center gap-3 p-3 text-xs" data-testid="session">
                <div class="mr-auto">
                  <p class="font-medium">
                    {{ s.deviceName || 'Unnamed device' }}
                    @if (s.isCurrent) {
                      <span class="ml-1 text-accent-fg">This device</span>
                    }
                  </p>
                  <p class="text-[11px] text-muted">
                    {{ s.ipAddress }} · signed in {{ date(s.createTime) | date: 'mediumDate' }}
                    @if (s.lastActiveTime) {
                      · active {{ ago(date(s.lastActiveTime)!) }}
                    }
                  </p>
                </div>
                <button
                  type="button"
                  class="btn"
                  [attr.aria-label]="'Sign out ' + (s.deviceName || 'unnamed device')"
                  (click)="revoke(s)"
                >
                  Sign out
                </button>
              </li>
            }
          </ul>
        } @else if (sessions.error()) {
          <p class="field-error" role="alert">{{ sessions.error() }}</p>
        } @else {
          <p class="text-muted" role="status">Loading…</p>
        }
      </section>
    </div>
  `,
})
export class Devices {
  private readonly api = inject(ApiClient);
  private readonly auth = inject(Auth);
  private readonly dialogs = inject(Dialogs);
  private readonly toasts = inject(Toasts);
  private readonly router = inject(Router);

  protected readonly sessions = new Loaded<Session[]>();
  protected readonly streams = new Loaded<PlaybackSession[]>();
  protected readonly ago = relativeTime;

  constructor() {
    const user = this.auth.user()?.id;
    const stop = inject(Events).watch([`users/${user}/playbackSessions`], {
      resync: () => void this.loadStreams(),
      event: () => void this.loadStreams(),
    });
    inject(DestroyRef).onDestroy(stop);
    void this.loadSessions();
    void this.loadStreams();
  }

  private loadSessions(): Promise<void> {
    return this.sessions.load(async () => {
      const response = await this.api.get(ListSessionsResponseSchema, '/v1/users/me/sessions', {
        query: { pageSize: 200 },
      });
      return response.sessions;
    });
  }

  private loadStreams(): Promise<void> {
    return this.streams.load(async () => {
      // Named, as one who manages the server would be given everyone's.
      const live = LIVE.map((s) => `state = ${State[s]}`).join(' OR ');
      const response = await this.api.get(
        ListPlaybackSessionsResponseSchema,
        '/v1/playbackSessions',
        { query: { pageSize: 100, filter: `userId = "${this.auth.user()?.id}" AND (${live})` } },
      );
      return response.playbackSessions;
    });
  }

  protected date(at: Timestamp | undefined): Date | null {
    return at ? timestampDate(at) : null;
  }

  protected state(session: PlaybackSession): string {
    return State[session.state];
  }

  protected position(session: PlaybackSession): string {
    return `${formatTimecode(seconds(session.position))} of ${formatTimecode(seconds(session.duration))}`;
  }

  protected async stop(session: PlaybackSession): Promise<void> {
    const sure = await this.dialogs.confirm({
      title: 'Stop this stream?',
      message: `${session.itemSummary?.title} stops on ${session.deviceName || session.clientName}.`,
      confirm: 'Stop',
      danger: true,
    });
    if (!sure) {
      return;
    }
    try {
      await this.api.post(
        PlaybackSessionSchema,
        url`/v1/playbackSessions/${session.id}:terminate`,
        { schema: TerminatePlaybackSessionRequestSchema, value: {} },
      );
      this.streams.value.update((list) => list?.filter((s) => s.id !== session.id) ?? null);
    } catch (error) {
      this.toasts.show(errorMessage(error), 'error');
      await this.loadStreams();
    }
  }

  protected async revoke(session: Session): Promise<void> {
    const sure = await this.dialogs.confirm({
      title: session.isCurrent ? 'Sign out of this device?' : 'Sign out that device?',
      message: session.isCurrent
        ? 'You will have to sign in again here.'
        : `${session.deviceName || 'The device'} will have to sign in again.`,
      confirm: 'Sign out',
      danger: true,
    });
    if (!sure) {
      return;
    }
    try {
      if (session.isCurrent) {
        await this.auth.signOut();
        await this.router.navigateByUrl('/sign-in');
        return;
      }
      await this.api.delete(url`/v1/users/me/sessions/${session.id}`);
      this.toasts.show('Signed out.', 'success');
    } catch (error) {
      this.toasts.show(errorMessage(error), 'error');
    }
    await this.loadSessions();
  }
}
