import {
  CdkFixedSizeVirtualScroll,
  CdkVirtualForOf,
  CdkVirtualScrollViewport,
} from '@angular/cdk/scrolling';
import { NgTemplateOutlet } from '@angular/common';
import {
  Component,
  computed,
  DestroyRef,
  effect,
  ElementRef,
  inject,
  input,
  output,
  signal,
  type TemplateRef,
  untracked,
  viewChild,
} from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';

export interface GridCell<T> {
  $implicit: T;
  /** How wide the card is, in pixels. */
  width: number;
}

const GAP = 16;
const SIDES = 20;
/** The two lines under a poster, and the space above them. */
const TEXT = 42;

/**
 * A grid of posters that only draws the rows in sight, so that thousands of
 * titles scroll as well as ten.
 */
@Component({
  selector: 'app-media-grid',
  imports: [CdkFixedSizeVirtualScroll, CdkVirtualForOf, CdkVirtualScrollViewport, NgTemplateOutlet],
  host: { class: 'block min-h-0' },
  template: `
    <cdk-virtual-scroll-viewport
      class="h-full"
      [itemSize]="rowHeight()"
      [minBufferPx]="rowHeight() * 3"
      [maxBufferPx]="rowHeight() * 6"
    >
      <div
        *cdkVirtualFor="let row of rows(); trackBy: index"
        class="grid content-start gap-x-4 overflow-hidden px-5 pt-4"
        [style.height.px]="rowHeight()"
        [style.grid-template-columns]="'repeat(' + columns() + ', minmax(0, 1fr))'"
      >
        @for (item of row; track item.id) {
          <ng-container
            *ngTemplateOutlet="card(); context: { $implicit: item, width: cardWidth() }"
          />
        }
      </div>
    </cdk-virtual-scroll-viewport>
  `,
})
export class MediaGrid<T extends { id: string }> {
  readonly items = input.required<readonly T[]>();
  readonly card = input.required<TemplateRef<GridCell<T>>>();
  readonly minWidth = input(150);
  /** Where to start, in pixels. */
  readonly start = input(0);
  /** The end of what is loaded is coming into sight. */
  readonly nearEnd = output<void>();

  /** How far down it is scrolled, in pixels. */
  offset = 0;

  private readonly viewport = viewChild.required(CdkVirtualScrollViewport);
  private readonly width = signal(1000);

  protected readonly columns = computed(() =>
    Math.max(2, Math.floor((this.width() - 2 * SIDES + GAP) / (this.minWidth() + GAP))),
  );
  protected readonly cardWidth = computed(() =>
    Math.floor((this.width() - 2 * SIDES - GAP * (this.columns() - 1)) / this.columns()),
  );
  protected readonly rowHeight = computed(() => Math.round(this.cardWidth() * 1.5) + TEXT + GAP);
  protected readonly rows = computed(() => {
    const items = this.items();
    const columns = this.columns();
    return Array.from({ length: Math.ceil(items.length / columns) }, (_, row) =>
      items.slice(row * columns, (row + 1) * columns),
    );
  });

  protected readonly index = (row: number) => row;

  constructor() {
    const host = inject<ElementRef<HTMLElement>>(ElementRef).nativeElement;
    const destroy = inject(DestroyRef);
    if (typeof ResizeObserver !== 'undefined') {
      const observer = new ResizeObserver(([entry]) => {
        if (entry.contentRect.width) {
          this.width.set(entry.contentRect.width);
          this.viewport().checkViewportSize();
        }
      });
      observer.observe(host);
      destroy.onDestroy(() => observer.disconnect());
    }

    let placed = false;
    effect((onCleanup) => {
      const viewport = this.viewport();
      const subscription = viewport.renderedRangeStream
        .pipe(takeUntilDestroyed(destroy))
        .subscribe((range) => {
          const rows = untracked(this.rows).length;
          if (rows && range.end >= rows - 2) {
            this.nearEnd.emit();
          }
        });
      subscription.add(
        viewport.elementScrolled().subscribe(() => {
          this.offset = viewport.measureScrollOffset();
        }),
      );
      onCleanup(() => subscription.unsubscribe());
    });
    effect(() => {
      const start = untracked(this.start);
      if (!placed && start && this.rows().length) {
        placed = true;
        this.offset = start;
        // Once the rows have their height.
        setTimeout(() => this.viewport().scrollToOffset(start));
      }
    });
  }
}
