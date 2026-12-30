import { Component, computed, input } from '@angular/core';

export interface Segment {
  text: string;
  marked: boolean;
}

const ENTITIES: Record<string, string> = {
  '&lt;': '<',
  '&gt;': '>',
  '&amp;': '&',
  '&quot;': '"',
  '&#34;': '"',
  '&#39;': "'",
};

/**
 * The pieces of a search snippet: escaped text in which <em> marks what
 * matched (spec section 4.6). They are shown as text, never as markup.
 */
export function segments(snippet: string): Segment[] {
  let marked = false;
  const out: Segment[] = [];
  for (const piece of snippet.split(/(<em>|<\/em>)/)) {
    if (piece === '<em>' || piece === '</em>') {
      marked = piece === '<em>';
    } else if (piece) {
      const text = piece.replace(/&(?:lt|gt|amp|quot|#34|#39);/g, (e) => ENTITIES[e]);
      out.push({ text, marked });
    }
  }
  return out;
}

/** A snippet with what matched marked, or else the plain text. */
@Component({
  selector: 'app-highlight',
  template: `@for (part of parts(); track $index) {
    @if (part.marked) {
      <mark class="rounded-[1px] bg-accent-soft text-accent-fg">{{ part.text }}</mark>
    } @else {
      <span>{{ part.text }}</span>
    }
  }`,
})
export class Highlight {
  readonly snippet = input<string>();
  readonly text = input('');

  protected readonly parts = computed(() => {
    const snippet = this.snippet();
    return snippet ? segments(snippet) : [{ text: this.text(), marked: false }];
  });
}
