import { type ParamMap } from '@angular/router';

export type Kind = 'movies' | 'tv';
export type View = 'all' | 'recent' | 'unwatched' | 'continuing' | 'favorites';

export interface Option {
  value: string;
  label: string;
}

/** The first of each is the default, and is sent as it stands. */
export const SORTS: Record<Kind, Option[]> = {
  movies: [
    { value: 'sortTitle', label: 'Title' },
    { value: 'releaseDate desc', label: 'Newest release' },
    { value: 'releaseDate', label: 'Oldest release' },
    { value: 'createTime desc', label: 'Recently added' },
    { value: 'runtime desc', label: 'Longest' },
    { value: 'runtime', label: 'Shortest' },
  ],
  tv: [
    { value: 'sortTitle', label: 'Title' },
    { value: 'firstAirDate desc', label: 'Newest first aired' },
    { value: 'firstAirDate', label: 'Oldest first aired' },
    { value: 'lastAirDate desc', label: 'Latest episode' },
    { value: 'createTime desc', label: 'Recently added' },
  ],
};

export const HDR: Option[] = [
  { value: 'any', label: 'Any HDR' },
  { value: 'HDR10', label: 'HDR10' },
  { value: 'HDR10_PLUS', label: 'HDR10+' },
  { value: 'DOLBY_VISION', label: 'Dolby Vision' },
  { value: 'HLG', label: 'HLG' },
];

export const CODECS: Option[] = [
  { value: 'h264', label: 'H.264' },
  { value: 'hevc', label: 'H.265 (HEVC)' },
  { value: 'av1', label: 'AV1' },
  { value: 'vp9', label: 'VP9' },
  { value: 'mpeg2video', label: 'MPEG-2' },
  { value: 'mpeg4', label: 'MPEG-4' },
  { value: 'vc1', label: 'VC-1' },
];

export const STATUSES: Option[] = [
  { value: 'RETURNING', label: 'Returning' },
  { value: 'ENDED', label: 'Ended' },
  { value: 'CANCELLED', label: 'Cancelled' },
  { value: 'IN_PRODUCTION', label: 'In production' },
  { value: 'PLANNED', label: 'Planned' },
  { value: 'PILOT', label: 'Pilot' },
];

/** The filters of a list, as its URL carries them. */
export interface Filters {
  sort: string;
  year: string;
  genre: string;
  codec: string;
  hdr: string;
  status: string;
  network: string;
}

export const FILTER_NAMES = ['year', 'genre', 'codec', 'hdr', 'status', 'network'] as const;

/** Reads the URL, leaving out what is no choice on offer. */
export function readFilters(kind: Kind, view: View, params: ParamMap): Filters {
  const choice = (name: string, options: Option[]) =>
    options.find((o) => o.value === params.get(name))?.value ?? '';
  const year = params.get('year') ?? '';
  const movies = kind === 'movies';
  return {
    sort: choice('sort', SORTS[kind]) || (view === 'recent' ? 'createTime desc' : 'sortTitle'),
    year: /^\d{4}$/.test(year) ? year : '',
    genre: params.get('genre')?.trim() ?? '',
    codec: movies ? choice('codec', CODECS) : '',
    hdr: movies ? choice('hdr', HDR) : '',
    status: movies ? '' : choice('status', STATUSES),
    network: movies ? '' : (params.get('network')?.trim() ?? ''),
  };
}

export function quote(value: string): string {
  return `"${value.replace(/\\/g, '\\\\').replace(/"/g, '\\"')}"`;
}

/** The AIP-160 filter for what a view shows with these filters. */
export function filterOf(kind: Kind, view: View, filters: Filters): string {
  const terms: string[] = [];
  if (view === 'unwatched') {
    terms.push(
      kind === 'movies' ? 'userState.played = false' : 'userState.unwatchedEpisodeCount > 0',
    );
  }
  if (view === 'continuing') {
    terms.push('status = RETURNING');
  }
  if (filters.year) {
    const field = kind === 'movies' ? 'releaseDate' : 'firstAirDate';
    terms.push(`${field} >= "${filters.year}-01-01"`, `${field} <= "${filters.year}-12-31"`);
  }
  if (filters.genre) {
    terms.push(`genres:${quote(filters.genre)}`);
  }
  if (filters.network) {
    terms.push(`networks:${quote(filters.network)}`);
  }
  if (filters.status) {
    terms.push(`status = ${filters.status}`);
  }
  if (filters.codec) {
    terms.push(`source.video.codec = ${quote(filters.codec)}`);
  }
  if (filters.hdr) {
    const ranges = filters.hdr === 'any' ? HDR.slice(1).map((o) => o.value) : [filters.hdr];
    // OR binds tighter than AND, so the choices need no parentheses.
    terms.push(ranges.map((r) => `playback.dynamicRanges:${r}`).join(' OR '));
  }
  return terms.join(' AND ');
}
