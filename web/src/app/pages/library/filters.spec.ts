import { convertToParamMap } from '@angular/router';

import { PagedList } from '../../core/paged-list';
import { filterOf, quote, readFilters } from './filters';

describe('filters', () => {
  const params = convertToParamMap({
    year: 'soon',
    hdr: 'any',
    codec: 'hevc',
    status: 'ENDED',
    network: ' HBO ',
    sort: 'rm -rf',
  });

  it('takes from the URL only what is on offer', () => {
    const movies = readFilters('movies', 'all', params);
    expect(movies).toMatchObject({ year: '', sort: 'sortTitle', status: '', network: '' });
    expect(readFilters('movies', 'recent', params).sort).toBe('createTime desc');
    const tv = readFilters('tv', 'all', params);
    expect(tv).toMatchObject({ codec: '', hdr: '', status: 'ENDED', network: 'HBO' });
  });

  it('writes the filter of each view', () => {
    expect(filterOf('movies', 'all', readFilters('movies', 'all', params))).toBe(
      'source.video.codec = "hevc" AND playback.dynamicRanges:HDR10 OR ' +
        'playback.dynamicRanges:HDR10_PLUS OR playback.dynamicRanges:DOLBY_VISION OR ' +
        'playback.dynamicRanges:HLG',
    );
    expect(filterOf('tv', 'unwatched', readFilters('tv', 'unwatched', params))).toBe(
      'userState.unwatchedEpisodeCount > 0 AND networks:"HBO" AND status = ENDED',
    );
    expect(filterOf('tv', 'continuing', readFilters('tv', 'all', convertToParamMap({})))).toBe(
      'status = RETURNING',
    );
    expect(quote('a "b" \\c')).toBe('"a \\"b\\" \\\\c"');
  });
});

describe('PagedList', () => {
  const pages = (ids: string[][]) => async (token: string) => {
    const page = Number(token || 0);
    return {
      items: ids[page].map((id) => ({ id })),
      nextPageToken: page + 1 < ids.length ? String(page + 1) : '',
      totalSize: ids.flat().length,
    };
  };
  const ids = (list: PagedList<{ id: string }>) => list.items().map((i) => i.id);

  it('reads page by page, once each, without repeating', async () => {
    const list = new PagedList(
      pages([
        ['a', 'b'],
        ['b', 'c'],
      ]),
    );
    await Promise.all([list.more(), list.more()]);
    expect(ids(list)).toEqual(['a', 'b']);
    await list.more();
    await list.more();
    expect(ids(list)).toEqual(['a', 'b', 'c']);
    expect(list.complete).toBe(true);
  });

  it('reads again as far as it had got, and drops what goes', async () => {
    const source = [['a'], ['b'], ['c']];
    const list = new PagedList((token) => pages(source)(token));
    await list.more();
    await list.more();
    source[0] = ['z'];
    await list.refresh();
    expect(ids(list)).toEqual(['z', 'b']);
    list.remove('z');
    list.remove('nothing');
    expect(list.total()).toBe(2);
  });

  it('ignores the answer to a question since withdrawn', async () => {
    let answer: () => void = () => undefined;
    const list = new PagedList<{ id: string }>(
      () =>
        new Promise((resolve) => {
          answer = () => resolve({ items: [{ id: 'late' }], nextPageToken: '' });
        }),
    );
    const read = list.more();
    list.cancel();
    answer();
    await read;
    expect(ids(list)).toEqual([]);
    expect(list.loading()).toBe(false);
  });
});
