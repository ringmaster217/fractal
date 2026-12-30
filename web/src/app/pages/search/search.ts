import { Component, computed, effect, inject, signal, untracked } from '@angular/core';
import { toSignal } from '@angular/core/rxjs-interop';
import { ActivatedRoute, Router, RouterLink } from '@angular/router';
import { type MessageShape } from '@bufbuild/protobuf';
import {
  SearchResponseSchema,
  type SearchResult,
  SearchResult_MatchReason as Reason,
  SearchResult_ResultType as Type,
} from '@gen/fractal/v1/search_pb';
import { TvShowSchema } from '@gen/fractal/v1/tv_pb';

import { ApiClient, url } from '../../core/api/client';
import { errorMessage } from '../../core/api/errors';
import { RecentSearches } from '../../core/recent-searches';
import { Player, type Target } from '../../player/player';
import { formatDuration, seconds } from '../../shared/format';
import { Highlight, segments } from '../../shared/highlight';
import { Icon } from '../../shared/icon';
import { AppImage } from '../../shared/image';
import { type Tab, Tabs } from '../../shared/tabs';
import { playability } from '../detail/playability';
import { Loaded } from '../detail/resource';
import { resultLink, TYPE_NAMES, TYPES } from './results';

const PAGE_SIZE = 30;
/** What the address calls each type. */
const PARAMS: Partial<Record<Type, string>> = {
  [Type.MOVIE]: 'movie',
  [Type.TV_SHOW]: 'tv',
  [Type.SEASON]: 'season',
  [Type.EPISODE]: 'episode',
  [Type.PERSON]: 'person',
};

type All = MessageShape<typeof SearchResponseSchema>;

/** A result as a row shows it. */
interface Row {
  key: string;
  type: Type;
  result: SearchResult;
  link: string[];
  queryParams?: Record<string, string>;
  title: string;
  titleSnippet?: string;
  showId: string;
  /** The parts of the line under the title, after the show's name. */
  meta: string[];
  snippet?: string;
  /** What the snippet is of, where it needs saying. */
  snippetLabel: string;
  target?: Target;
}

interface Typed {
  results: SearchResult[];
  nextPageToken: string;
}

/** What a search found (spec section 4.6). */
@Component({
  selector: 'app-search',
  imports: [AppImage, Highlight, Icon, RouterLink, Tabs],
  templateUrl: './search.html',
})
export class Search {
  private readonly api = inject(ApiClient);
  private readonly router = inject(Router);
  private readonly route = inject(ActivatedRoute);
  private readonly player = inject(Player);
  protected readonly recent = inject(RecentSearches);
  protected readonly Type = Type;
  protected readonly names = TYPE_NAMES;

  private readonly params = toSignal(this.route.queryParamMap, { requireSync: true });
  protected readonly query = computed(() => (this.params().get('q') ?? '').trim());
  /** The type shown alone, or unspecified for all. */
  protected readonly type = computed(() => {
    const asked = this.params().get('type');
    return TYPES.find((t) => PARAMS[t] === asked) ?? Type.RESULT_TYPE_UNSPECIFIED;
  });

  /** The best of every type, which also counts them. */
  protected readonly all = new Loaded<All>();
  /** The pages of one type. */
  protected readonly typed = new Loaded<Typed>();
  protected readonly loadingMore = signal(false);
  protected readonly moreError = signal('');
  private readonly shows = signal(new Map<string, string>());

  protected readonly tabs = computed<Tab[]>(() => {
    const response = this.all.value();
    if (!response) {
      return [];
    }
    const counts = TYPES.map((type) => ({
      type,
      count: response.groupCounts[Type[type]] ?? 0,
    }));
    return [
      { id: '', label: `All (${response.totalSize ?? 0})` },
      ...counts
        // Seasons are seldom matched: no tab for none.
        .filter(({ type, count }) => type !== Type.SEASON || count > 0 || this.type() === type)
        .map(({ type, count }) => ({
          id: PARAMS[type]!,
          label: `${TYPE_NAMES[type].many} (${count})`,
        })),
    ];
  });
  protected readonly tab = computed(() => PARAMS[this.type()] ?? '');

  /**
   * The words a misspelt query was taken to be: those marked in the best
   * result. Empty when it was taken as written.
   */
  protected readonly corrected = computed(() => {
    const response = this.all.value();
    if (!response?.queryInterpretation?.corrected) {
      return null;
    }
    const highlights = response.results[0]?.highlights ?? {};
    const snippet = ['title', 'name', 'originalTitle', 'alternateTitle']
      .map((field) => highlights[field])
      .find((s) => s);
    const words = segments(snippet ?? '')
      .filter((s) => s.marked)
      .map((s) => s.text);
    return words.join(' ');
  });

  /** Under a heading for each type when all are shown, the best first. */
  protected readonly sections = computed(() => {
    const type = this.type();
    if (type !== Type.RESULT_TYPE_UNSPECIFIED) {
      const results = this.typed.value()?.results ?? [];
      return results.length ? [{ type, rows: results.map((r) => this.row(r)), more: 0 }] : [];
    }
    const response = this.all.value();
    const results = response?.results ?? [];
    return [...new Set(results.map((r) => r.type))].map((t) => {
      const rows = results.filter((r) => r.type === t).map((r) => this.row(r));
      const count = response?.groupCounts[Type[t]] ?? 0;
      return { type: t, rows, more: count > rows.length ? count : 0 };
    });
  });

  constructor() {
    effect(() => {
      const query = this.query();
      untracked(() => void this.search(query));
    });
    effect(() => {
      const query = this.query();
      const type = this.type();
      untracked(() => void this.searchType(query, type));
    });
  }

  private async search(query: string): Promise<void> {
    this.all.clear();
    if (query) {
      await this.all.load(async () => {
        const response = await this.ask({ query });
        void this.nameShows(response.results);
        return response;
      });
    }
  }

  private async searchType(query: string, type: Type): Promise<void> {
    this.typed.clear();
    this.moreError.set('');
    this.loadingMore.set(false);
    if (query && type !== Type.RESULT_TYPE_UNSPECIFIED) {
      await this.typed.load(async () => {
        const { results, nextPageToken } = await this.ask({
          query,
          types: Type[type],
          pageSize: PAGE_SIZE,
        });
        void this.nameShows(results);
        return { results, nextPageToken };
      });
    }
  }

  private ask(query: Record<string, string | number>) {
    return this.api.get(SearchResponseSchema, '/v1:search', { query });
  }

  protected async loadMore(): Promise<void> {
    const shown = this.typed.value();
    if (!shown?.nextPageToken || this.loadingMore()) {
      return;
    }
    this.loadingMore.set(true);
    this.moreError.set('');
    try {
      const next = await this.ask({
        query: this.query(),
        types: Type[this.type()],
        pageSize: PAGE_SIZE,
        pageToken: shown.nextPageToken,
      });
      void this.nameShows(next.results);
      // Not onto the results of another search.
      if (this.typed.value() === shown) {
        this.typed.value.set({
          results: [...shown.results, ...next.results],
          nextPageToken: next.nextPageToken,
        });
      }
    } catch (error) {
      this.moreError.set(errorMessage(error));
    } finally {
      this.loadingMore.set(false);
    }
  }

  /** Reads the titles of the shows that seasons and episodes are of. */
  private async nameShows(results: SearchResult[]): Promise<void> {
    const ids = new Set(
      results.flatMap((r) =>
        r.resource.case === 'season' || r.resource.case === 'episode'
          ? [r.resource.value.tvShowId]
          : [],
      ),
    );
    await Promise.all(
      [...ids]
        .filter((id) => !this.shows().has(id))
        .map(async (id) => {
          try {
            const show = await this.api.get(TvShowSchema, url`/v1/tvShows/${id}`);
            this.shows.update((shows) => new Map(shows).set(id, show.title));
          } catch {
            // The row does without.
          }
        }),
    );
  }

  protected showName(id: string): string {
    return this.shows().get(id) ?? '';
  }

  protected choose(tab: string): void {
    if (tab !== this.tab()) {
      void this.router.navigate([], {
        relativeTo: this.route,
        queryParams: { q: this.query(), type: tab || null },
        replaceUrl: true,
      });
    }
  }

  protected showAll(type: Type): void {
    this.choose(PARAMS[type]!);
  }

  protected play(target: Target): void {
    void this.player.play(target);
  }

  protected image(result: SearchResult) {
    const r = result.resource;
    switch (r.case) {
      case 'movie':
      case 'tvShow':
      case 'season':
        return r.value.images?.poster;
      case 'episode':
        return r.value.images?.still;
      case 'person':
        return r.value.profileImage;
      default:
        return undefined;
    }
  }

  private row(result: SearchResult): Row {
    const { resource, highlights } = result;
    const id = resource.value?.id ?? '';
    let title = '';
    let showId = '';
    let meta: string[] = [];
    let target: Target | undefined;
    let linkId = id;
    switch (resource.case) {
      case 'movie': {
        const m = resource.value;
        title = m.title;
        meta = [String(m.releaseDate?.year || ''), length(m.runtime)];
        if (playability(m.source, m.playback).playable) {
          target = { kind: 'movie', id };
        }
        break;
      }
      case 'tvShow':
        title = resource.value.title;
        meta = [String(resource.value.firstAirDate?.year || '')];
        break;
      case 'season': {
        const s = resource.value;
        title = s.title || (s.seasonNumber ? `Season ${s.seasonNumber}` : 'Specials');
        showId = s.tvShowId;
        meta = [`${s.episodeCount} episodes`];
        // A season's page is its show's, told which by number.
        linkId = String(s.seasonNumber);
        break;
      }
      case 'episode': {
        const e = resource.value;
        title = e.title;
        showId = e.tvShowId;
        const two = (n: number) => String(n).padStart(2, '0');
        meta = [`S${two(e.seasonNumber)}E${two(e.episodeNumber)}`, length(e.runtime)];
        if (playability(e.source, e.playback).playable) {
          target = { kind: 'episode', id };
        }
        break;
      }
      case 'person': {
        const p = resource.value;
        title = p.name;
        const titles = p.creditCount === 1 ? '1 title' : `${p.creditCount} titles`;
        meta = [p.knownForDepartment, titles];
        break;
      }
    }
    const [snippet, snippetLabel] = matched(result);
    return {
      key: `${result.type}:${showId}:${id}`,
      type: result.type,
      result,
      ...resultLink(result.type, linkId, showId),
      title,
      titleSnippet: highlights['title'] ?? highlights['name'],
      showId,
      meta: meta.filter((m) => m),
      snippet,
      snippetLabel,
      target,
    };
  }
}

function length(runtime?: { seconds: bigint; nanos: number }): string {
  return runtime ? formatDuration(seconds(runtime)) : '';
}

/** Why a result is one, where its title does not show it. */
function matched(result: SearchResult): [string | undefined, string] {
  const fields: [string, string][] = [
    ['originalTitle', 'Original title: '],
    ['alternateTitle', 'Also known as '],
    ['tagline', ''],
    ['overview', ''],
    ['filePath', 'File: '],
  ];
  for (const [field, label] of fields) {
    if (result.highlights[field]) {
      return [result.highlights[field], label];
    }
  }
  const credit =
    result.matchReasons.includes(Reason.CAST_CREDIT) ||
    result.matchReasons.includes(Reason.CREW_CREDIT);
  return [undefined, credit ? 'Matched by someone in its cast or crew' : ''];
}
