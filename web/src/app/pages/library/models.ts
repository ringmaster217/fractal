import { type Image } from '@gen/fractal/v1/image_pb';
import { PlaybackInfo_State, VideoStream_DynamicRange } from '@gen/fractal/v1/media_pb';
import { type Movie } from '@gen/fractal/v1/movie_pb';
import { type TvShow } from '@gen/fractal/v1/tv_pb';

import { type Target } from '../../player/player';
import { type Badge } from '../../shared/cards';
import { playability } from '../detail/playability';

/** What a poster card shows of a title. */
export interface Poster {
  id: string;
  title: string;
  meta: string;
  image?: Image;
  link: string[];
  progress: number;
  badges: Badge[];
  /** What the card's play button plays, if it has one. */
  play?: Target;
}

export function resolution(width: number, height: number): string {
  if (!width || !height) {
    return '';
  }
  // Wide films are cropped in height, so their width says more.
  if (width >= 3200 || height >= 2000) {
    return '4K';
  }
  if (width >= 1800 || height >= 1000) {
    return '1080p';
  }
  return width >= 1200 || height >= 700 ? '720p' : 'SD';
}

const PLAYBACK: Partial<Record<PlaybackInfo_State, Badge>> = {
  [PlaybackInfo_State.NOT_TRANSCODED]: { text: 'NOT TRANSCODED' },
  [PlaybackInfo_State.TRANSCODING]: { text: 'TRANSCODING', tone: 'accent' },
  [PlaybackInfo_State.PARTIAL]: { text: 'PARTIAL', tone: 'accent' },
  [PlaybackInfo_State.STALE]: { text: 'STALE', tone: 'warn' },
};

const WATCHED: Badge = { text: '✓ Watched', tone: 'success' };

export function moviePoster(movie: Movie): Poster {
  const video = movie.source?.video;
  const size = video ? resolution(video.width, video.height) : '';
  const hdr =
    video &&
    video.dynamicRange !== VideoStream_DynamicRange.SDR &&
    video.dynamicRange !== VideoStream_DynamicRange.DYNAMIC_RANGE_UNSPECIFIED;
  const badges: Badge[] = [];
  if (size) {
    badges.push({ text: hdr ? `${size} HDR` : size });
  }
  const playback = movie.playback && PLAYBACK[movie.playback.state];
  if (playback) {
    badges.push(playback);
  }
  if (movie.userState?.played) {
    badges.push(WATCHED);
  }
  return {
    id: movie.id,
    title: movie.title,
    meta: movie.releaseDate?.year ? String(movie.releaseDate.year) : '',
    image: movie.images?.poster,
    link: ['/movies', movie.id],
    progress: movie.userState?.percentComplete ?? 0,
    badges,
    play: playability(movie.source, movie.playback).playable
      ? { kind: 'movie', id: movie.id }
      : undefined,
  };
}

export function showPoster(show: TvShow): Poster {
  const badges: Badge[] = [];
  const rollup = show.playbackRollup;
  if (rollup?.transcodingCount) {
    badges.push({ text: 'TRANSCODING', tone: 'accent' });
  } else if (rollup && rollup.readyCount < rollup.totalCount) {
    badges.push({ text: `${rollup.readyCount}/${rollup.totalCount} READY` });
  }
  const unwatched = show.userState?.unwatchedEpisodeCount;
  if (unwatched) {
    badges.push({ text: `${unwatched} new`, tone: 'accent' });
  } else if (show.userState?.watchedEpisodeCount) {
    badges.push(WATCHED);
  }
  const first = show.firstAirDate?.year;
  const episodes = `${show.episodeCount} ${show.episodeCount === 1 ? 'episode' : 'episodes'}`;
  return {
    id: show.id,
    title: show.title,
    meta: first ? `${first} · ${episodes}` : episodes,
    image: show.images?.poster,
    link: ['/tv', show.id],
    progress: 0,
    badges,
  };
}
