import { type Image } from '@gen/fractal/v1/image_pb';
import {
  type ContinueWatchingItem,
  ContinueWatchingItem_Reason,
} from '@gen/fractal/v1/watch_state_pb';

import { type Target } from '../../player/player';
import { formatDuration, seconds } from '../../shared/format';

/** What a backdrop card shows of something to carry on with. */
export interface Resume {
  id: string;
  title: string;
  subtitle: string;
  note: string;
  image?: Image;
  link: string[];
  progress: number;
  play: Target;
}

export function resumeCard(item: ContinueWatchingItem): Resume {
  const state = item.watchState;
  const id = item.item.value ?? '';
  const left = seconds(state?.duration) - seconds(state?.position);
  const next = item.reason === ContinueWatchingItem_Reason.NEXT_UP;
  return {
    id,
    play: { kind: item.item.case === 'movieId' ? 'movie' : 'episode', id },
    title: item.title,
    subtitle: item.subtitle,
    note: next ? 'Next up' : left > 0 ? `${formatDuration(left)} left` : '',
    image: item.images?.still ?? item.images?.backdrop ?? item.images?.poster,
    link: [item.item.case === 'movieId' ? '/movies' : '/episodes', id],
    progress: next ? 0 : (state?.percentComplete ?? 0),
  };
}
