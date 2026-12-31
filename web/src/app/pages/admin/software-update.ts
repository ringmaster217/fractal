import { Component, computed, DestroyRef, inject, signal } from '@angular/core';
import { timestampDate } from '@bufbuild/protobuf/wkt';
import {
  CheckForSoftwareUpdateRequestSchema,
  InstallSoftwareUpdateRequestSchema,
  type SoftwareUpdate,
  SoftwareUpdate_State as State,
  SoftwareUpdateSchema,
} from '@gen/fractal/v1/software_update_pb';

import { ApiClient } from '../../core/api/client';
import { errorMessage } from '../../core/api/errors';
import { Dialogs } from '../../shared/dialog';
import { relativeTime } from '../../shared/format';
import { Loaded } from '../detail/resource';
import { BLOCKERS } from './software-update-text';

const EVERY_MS = 5_000;

/** The states that change without anyone doing anything. */
const UNDER_WAY = [State.DOWNLOADING, State.WAITING_FOR_IDLE, State.RESTARTING];

const STATES: Record<State, string> = {
  [State.STATE_UNSPECIFIED]: '',
  [State.UP_TO_DATE]: 'This is the latest version.',
  [State.AVAILABLE]: 'A newer version is available.',
  [State.DOWNLOADING]: 'Downloading the new version…',
  [State.WAITING_FOR_IDLE]:
    'Ready to install, once nothing is being watched and no scan or other task is running.',
  [State.RESTARTING]: 'Restarting into the new version…',
};

/** The version the server runs and the one there is, and buttons to move on. */
@Component({
  selector: 'app-software-update',
  template: `
    <section class="card flex flex-col gap-2 p-4" aria-labelledby="software-update-title">
      <h2 class="text-[13px] font-semibold" id="software-update-title">Software update</h2>
      @if (data.value(); as update) {
        <p class="text-xs">
          Running <span class="font-mono">{{ update.currentVersion }}</span>
          @if (update.latestVersion && update.latestVersion !== update.currentVersion) {
            ·
            <a
              class="text-accent underline"
              target="_blank"
              rel="noreferrer"
              [href]="update.releaseUrl"
            >
              {{ update.latestVersion }} release notes
            </a>
          }
        </p>
        <div class="flex flex-col gap-1 text-xs" aria-live="polite">
          @if (state(); as text) {
            <p>{{ text }}</p>
          }
          @if (blocker(); as text) {
            <p class="text-muted">{{ text }}</p>
          }
          @if (update.error; as error) {
            <p class="field-error">{{ error.message }}</p>
          }
          @if (checked(); as when) {
            <p class="text-[11px] text-muted">Last checked {{ when }}.</p>
          }
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <button type="button" class="btn" [disabled]="busy()" (click)="check()">Check now</button>
          @if (installable()) {
            <button type="button" class="btn btn-primary" [disabled]="busy()" (click)="install()">
              Update now
            </button>
          }
        </div>
      } @else if (data.error()) {
        <p class="field-error" role="alert">{{ data.error() }}</p>
      } @else {
        <p class="text-xs text-muted" role="status">Loading…</p>
      }
      @if (failed()) {
        <p class="field-error" role="alert">{{ failed() }}</p>
      }
    </section>
  `,
})
export class SoftwareUpdateCard {
  private readonly api = inject(ApiClient);
  private readonly dialogs = inject(Dialogs);

  protected readonly data = new Loaded<SoftwareUpdate>();
  protected readonly busy = signal(false);
  protected readonly failed = signal('');

  protected readonly state = computed(() => STATES[this.data.value()?.state ?? 0]);
  protected readonly blocker = computed(() => BLOCKERS[this.data.value()?.blocker ?? 0]);
  protected readonly installable = computed(() => {
    const update = this.data.value();
    return (
      !!update &&
      !update.blocker &&
      (update.state === State.AVAILABLE || update.state === State.WAITING_FOR_IDLE)
    );
  });
  protected readonly checked = computed(() => {
    const at = this.data.value()?.lastCheckTime;
    return at ? relativeTime(timestampDate(at)) : '';
  });

  constructor() {
    const timer = setInterval(() => {
      // A server that is restarting does not answer: what was read stays.
      if (UNDER_WAY.includes(this.data.value()?.state ?? State.STATE_UNSPECIFIED)) {
        void this.load();
      }
    }, EVERY_MS);
    inject(DestroyRef).onDestroy(() => clearInterval(timer));
    void this.load();
  }

  private load(): Promise<void> {
    return this.data.load(() => this.api.get(SoftwareUpdateSchema, '/v1/softwareUpdate'));
  }

  protected check(): Promise<void> {
    return this.act(() =>
      this.api.post(SoftwareUpdateSchema, '/v1/softwareUpdate:check', {
        schema: CheckForSoftwareUpdateRequestSchema,
        value: {},
      }),
    );
  }

  protected async install(): Promise<void> {
    const sure = await this.dialogs.confirm({
      title: 'Update now?',
      message: 'The server restarts, and whatever is being watched stops while it does.',
      confirm: 'Update',
    });
    if (sure) {
      await this.act(() =>
        this.api.post(SoftwareUpdateSchema, '/v1/softwareUpdate:install', {
          schema: InstallSoftwareUpdateRequestSchema,
          value: {},
        }),
      );
    }
  }

  private async act(call: () => Promise<SoftwareUpdate>): Promise<void> {
    this.busy.set(true);
    this.failed.set('');
    try {
      this.data.value.set(await call());
    } catch (error) {
      this.failed.set(errorMessage(error));
    } finally {
      this.busy.set(false);
    }
  }
}
