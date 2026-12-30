import { SearchResult_ResultType as Type } from '@gen/fractal/v1/search_pb';

/** The types of result, in the order they are listed. */
export const TYPES = [Type.MOVIE, Type.TV_SHOW, Type.SEASON, Type.EPISODE, Type.PERSON] as const;

export const TYPE_NAMES: Record<Type, { one: string; many: string }> = {
  [Type.RESULT_TYPE_UNSPECIFIED]: { one: '', many: '' },
  [Type.MOVIE]: { one: 'Movie', many: 'Movies' },
  [Type.TV_SHOW]: { one: 'TV show', many: 'TV Shows' },
  [Type.SEASON]: { one: 'Season', many: 'Seasons' },
  [Type.EPISODE]: { one: 'Episode', many: 'Episodes' },
  [Type.PERSON]: { one: 'Person', many: 'People' },
};

/** Where the page of a result is. A season's is its show's, at that season. */
export function resultLink(
  type: Type,
  id: string,
  tvShowId = '',
): { link: string[]; queryParams?: Record<string, string> } {
  switch (type) {
    case Type.MOVIE:
      return { link: ['/movies', id] };
    case Type.TV_SHOW:
      return { link: ['/tv', id] };
    case Type.SEASON:
      return { link: ['/tv', tvShowId], queryParams: { season: id } };
    case Type.EPISODE:
      return { link: ['/episodes', id] };
    default:
      return { link: ['/people', id] };
  }
}
