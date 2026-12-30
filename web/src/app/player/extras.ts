import { ListMarkersResponseSchema, type Marker, Marker_Type } from '@gen/fractal/v1/marker_pb';
import { type PlaybackInfo } from '@gen/fractal/v1/media_pb';
import { type TrickplayIndex, TrickplayIndexSchema } from '@gen/fractal/v1/trickplay_pb';
import {
  type Episode,
  ListEpisodesResponseSchema,
  ListSeasonsResponseSchema,
} from '@gen/fractal/v1/tv_pb';

import { type ApiClient, url } from '../core/api/client';
import { playability } from '../pages/detail/playability';
import { seconds } from '../shared/format';

/** What the player shows besides the picture. None of it is needed to play. */

/** A part that may be skipped, in seconds. */
export interface Skippable {
  type: Marker_Type;
  start: number;
  end: number;
  to: number;
}

const SKIP_LABELS: Partial<Record<Marker_Type, string>> = {
  [Marker_Type.INTRO]: 'Skip intro',
  [Marker_Type.RECAP]: 'Skip recap',
  [Marker_Type.CREDITS]: 'Skip credits',
  [Marker_Type.PREVIEW]: 'Skip preview',
  [Marker_Type.COMMERCIAL]: 'Skip commercial',
};

export function skipLabel(part: Skippable): string {
  return SKIP_LABELS[part.type] ?? 'Skip';
}

/** The part being played, if skipping it would go forward. */
export function skippableAt(parts: Skippable[], position: number): Skippable | undefined {
  return parts.find((p) => position >= p.start && position < p.end && p.to > position);
}

export async function readMarkers(api: ApiClient, path: string): Promise<Skippable[]> {
  const { markers } = await api.get(ListMarkersResponseSchema, `${path}/markers`, {
    query: { pageSize: 200 },
  });
  return markers.filter((m) => m.enabled).map(part);
}

function part(marker: Marker): Skippable {
  const end = seconds(marker.endTime);
  return {
    type: marker.type,
    start: seconds(marker.startTime),
    end,
    to: marker.skipToTime ? seconds(marker.skipToTime) : end,
  };
}

/** The sheets of thumbnails of one width (spec section 6.8). */
export interface Thumbnails {
  index: TrickplayIndex;
  /** The sheets' addresses, with the token they need. */
  sheets: string[];
}

/** Where on its sheet the picture of a moment is, drawn at a width. */
export interface Thumbnail {
  width: number;
  height: number;
  image: string;
  size: string;
  offset: string;
}

/** The width thumbnails are drawn at. */
export const THUMBNAIL_WIDTH = 192;

/** Reads the index of the narrowest set that is wide enough, or the widest. */
export async function readThumbnails(
  api: ApiClient,
  playback: PlaybackInfo,
  token: string,
): Promise<Thumbnails | null> {
  const sets = [...(playback.trickplay?.sets ?? [])].sort((a, b) => a.width - b.width);
  const set = sets.find((s) => s.width >= THUMBNAIL_WIDTH) ?? sets.at(-1);
  if (!set) {
    return null;
  }
  const index = await api.get(TrickplayIndexSchema, set.indexPath, {
    auth: false,
    query: { token },
  });
  const base = new URL(set.indexPath, location.origin);
  const sheets = index.sheets.map((sheet) => {
    const { pathname, search } = new URL(sheet, base);
    return pathname + search;
  });
  return { index, sheets };
}

export function thumbnailAt(thumbnails: Thumbnails, position: number): Thumbnail | null {
  const { index, sheets } = thumbnails;
  const interval = seconds(index.interval);
  if (!interval || !index.width || !index.columns || !index.rows || !index.thumbnailCount) {
    return null;
  }
  const n = Math.min(Math.max(0, Math.floor(position / interval)), index.thumbnailCount - 1);
  const perSheet = index.columns * index.rows;
  const sheet = sheets[Math.floor(n / perSheet)];
  if (!sheet) {
    return null;
  }
  const width = THUMBNAIL_WIDTH;
  const height = Math.round((width * index.height) / index.width);
  const column = (n % perSheet) % index.columns;
  const row = Math.floor((n % perSheet) / index.columns);
  return {
    width,
    height,
    image: `url("${sheet}")`,
    size: `${width * index.columns}px ${height * index.rows}px`,
    offset: `${-column * width}px ${-row * height}px`,
  };
}

/**
 * The episode that comes after one in its series, if it can be played. A
 * season is followed by the next; the specials are not carried on from.
 */
export async function episodeAfter(api: ApiClient, episode: Episode): Promise<Episode | null> {
  const show = url`/v1/tvShows/${episode.tvShowId}/seasons`;
  const first = async (season: number, filter: string) =>
    (
      await api.get(ListEpisodesResponseSchema, `${show}/${season}/episodes`, {
        query: { filter, pageSize: 1 },
      })
    ).episodes[0];

  let next = await first(episode.seasonNumber, `episodeNumber > ${episode.episodeNumber}`);
  if (!next && episode.seasonNumber > 0) {
    const { seasons } = await api.get(ListSeasonsResponseSchema, show, {
      query: { pageSize: 200 },
    });
    const later = seasons
      .map((s) => s.seasonNumber)
      .filter((n) => n > episode.seasonNumber)
      .sort((a, b) => a - b);
    for (const season of later) {
      next = await first(season, '');
      if (next) {
        break;
      }
    }
  }
  return next && playability(next.source, next.playback).playable ? next : null;
}
