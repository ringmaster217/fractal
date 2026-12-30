import { Component, computed, input } from '@angular/core';
import { type StorageLocation } from '@gen/fractal/v1/storage_location_pb';

import { formatBytes } from '../../shared/format';

/**
 * How a location's disk is taken: by others, by transcodes, held back in
 * reserve, promised to jobs not yet done, and free for more.
 */
@Component({
  selector: 'app-capacity-bar',
  template: `
    @if (location().capacityBytes) {
      <div
        class="flex h-2 overflow-hidden rounded-full bg-faint"
        role="img"
        [attr.aria-label]="described()"
      >
        @for (part of parts(); track part.name) {
          <div [class]="part.color" [style.width.%]="part.percent"></div>
        }
      </div>
      @if (legend()) {
        <dl class="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-[11px]">
          @for (part of parts(); track part.name) {
            <div class="flex items-center gap-1.5">
              <span class="size-2 rounded-full" [class]="part.color" aria-hidden="true"></span>
              <dt class="text-muted">{{ part.name }}</dt>
              <dd class="tabular-nums">{{ part.size }}</dd>
            </div>
          }
        </dl>
      } @else {
        <p class="mt-1 text-[11px] text-muted">{{ brief() }}</p>
      }
    } @else {
      <p class="text-[11px] text-muted">Capacity unknown</p>
    }
  `,
})
export class CapacityBar {
  readonly location = input.required<StorageLocation>();
  /** Whether each part is named below. */
  readonly legend = input(false);

  private readonly amounts = computed(() => {
    const l = this.location();
    const total = Number(l.capacityBytes);
    const available = Number(l.availableBytes);
    const copies = Math.min(Number(l.usedBytes), total - available);
    const reserved = Math.min(Number(l.reservedBytes), available);
    const pending = Math.min(Number(l.pendingBytes), available - reserved);
    return {
      total,
      other: Math.max(0, total - available - copies),
      copies,
      reserved,
      pending,
      free: available - reserved - pending,
    };
  });

  protected readonly parts = computed(() => {
    const a = this.amounts();
    return [
      { name: 'Other files', bytes: a.other, color: 'bg-muted' },
      { name: 'Transcodes', bytes: a.copies, color: 'bg-accent' },
      { name: 'Reserved', bytes: a.reserved, color: 'bg-warn' },
      { name: 'Pending jobs', bytes: a.pending, color: 'bg-accent-fg' },
      { name: 'Free', bytes: a.free, color: 'bg-faint' },
    ].map((p) => ({
      ...p,
      percent: a.total ? (p.bytes / a.total) * 100 : 0,
      size: formatBytes(p.bytes),
    }));
  });

  protected readonly brief = computed(() => {
    const a = this.amounts();
    return `${formatBytes(a.free)} free for transcodes, of ${formatBytes(a.total)}`;
  });

  protected readonly described = computed(() =>
    this.parts()
      .map((p) => `${p.name}: ${p.size}`)
      .join(', '),
  );
}
