import { Permission } from '@gen/fractal/v1/user_pb';

import { sectionOf, visibleSections } from './nav';

describe('navigation', () => {
  const ids = (...held: Permission[]) => visibleSections((p) => held.includes(p)).map((s) => s.id);

  it('offers only what the user may use', () => {
    expect(ids(Permission.LIBRARY_READ)).toEqual(['home', 'movies', 'tv', 'search']);
    expect(ids(Permission.LIBRARY_READ, Permission.TRANSCODE_MANAGE)).toContain('jobs');
    expect(ids(Permission.SERVER_MANAGE)).toContain('admin');
  });

  it('hides items inside a section too', () => {
    const jobs = visibleSections((p) => p === Permission.TRANSCODE_MANAGE).find(
      (s) => s.id === 'jobs',
    );
    const paths = jobs?.groups.flatMap((g) => g.items.map((i) => i.path));
    expect(paths).toContain('jobs/profiles');
    expect(paths).not.toContain('jobs/workers');
  });

  it('knows which section a page is in', () => {
    expect(sectionOf('/admin/users?x=1')).toBe('admin');
    expect(sectionOf('/')).toBe('home');
    expect(sectionOf('/home/recent')).toBe('home');
  });
});
