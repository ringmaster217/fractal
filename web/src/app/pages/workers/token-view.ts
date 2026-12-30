import {
  Component,
  computed,
  inject,
  input,
  type OnDestroy,
  type OnInit,
  signal,
} from '@angular/core';
import { fromJson } from '@bufbuild/protobuf';
import { type Worker, WorkerSchema } from '@gen/fractal/v1/worker_pb';

import { Events } from '../../core/events';
import { CopyField } from '../../shared/copy-field';
import { connected } from './worker-data';

/**
 * A token just made, which is not shown again, and the command that starts a
 * worker with it.
 */
@Component({
  selector: 'app-token-view',
  imports: [CopyField],
  host: { class: 'flex flex-col gap-4' },
  template: `
    <p class="rounded border border-warn/40 bg-warn/12 px-3 py-2 text-xs" role="note">
      The token is shown only now. Copy it before closing.
    </p>
    <app-copy-field label="Token" [value]="token()" />
    <label class="field">
      <span class="field-label">Address the worker reaches this server at</span>
      <input
        class="input"
        type="url"
        name="address"
        [value]="address()"
        (input)="address.set($any($event.target).value)"
      />
      @if (local()) {
        <span class="field-hint">
          This address only works on the server's own machine. Give its name or address on your
          network.
        </span>
      }
    </label>
    <app-copy-field label="Command" [rows]="4" [value]="command()" />
    <p class="text-xs text-muted">
      Run it on the machine that is to transcode, which needs the fractal program and FFmpeg.
      {{ enrolls() ? 'The same command starts any number of workers in the pool.' : '' }}
    </p>
    @if (workerId()) {
      <p class="text-xs" role="status" data-testid="connection">
        @if (joined()) {
          <span class="text-success">The worker has connected.</span>
        } @else {
          Waiting for the worker to connect…
        }
      </p>
    }
  `,
})
export class TokenView implements OnInit, OnDestroy {
  readonly token = input.required<string>();
  /** The persistent worker the token belongs to, watched for connecting. */
  readonly workerId = input('');
  /** Whether it is a pool's enrollment token. */
  readonly enrolls = input(false);

  protected readonly address = signal(location.origin);
  protected readonly local = computed(() => /\/\/(localhost|127\.|\[::1\])/.test(this.address()));
  protected readonly command = computed(
    () => `FRACTAL_TOKEN='${this.token()}' fractal worker --server '${this.address()}'`,
  );
  private readonly worker = signal<Worker | null>(null);
  protected readonly joined = computed(() => {
    const worker = this.worker();
    return !!worker && connected(worker);
  });

  private readonly events = inject(Events);
  private stop?: () => void;

  ngOnInit(): void {
    const id = this.workerId();
    if (!id) {
      return;
    }
    this.stop = this.events.watch([`workers/${id}`], {
      resync: () => undefined,
      event: (event) => {
        if (event.resourceType === 'Worker' && event.payload && event.type !== 'RESOURCE_DELETED') {
          this.worker.set(fromJson(WorkerSchema, event.payload, { ignoreUnknownFields: true }));
        }
      },
    });
  }

  ngOnDestroy(): void {
    this.stop?.();
  }
}
