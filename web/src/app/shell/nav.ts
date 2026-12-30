import { Permission } from '@gen/fractal/v1/user_pb';

import { type IconName } from '../shared/icon';

export interface PanelItem {
  /** The route, without its leading slash. */
  path: string;
  label: string;
  /** The page's title where the label alone would not say enough. */
  title?: string;
  permission?: Permission;
}

export interface PanelGroup {
  label?: string;
  items: PanelItem[];
}

/** An entry of the rail, with what its panel lists. */
export interface Section {
  id: string;
  label: string;
  icon: IconName;
  permission?: Permission;
  groups: PanelGroup[];
}

const { LIBRARY_READ: read, TRANSCODE_MANAGE: transcode, SERVER_MANAGE: manage } = Permission;

export const SECTIONS: Section[] = [
  {
    id: 'home',
    label: 'Home',
    icon: 'home',
    groups: [
      {
        items: [
          { path: '', label: 'Overview', title: 'Home' },
          { path: 'home/continue', permission: read, label: 'Continue Watching' },
          { path: 'home/next-up', permission: read, label: 'Next Up' },
          { path: 'home/recent', permission: read, label: 'Recently Added' },
          { path: 'home/favorites', permission: read, label: 'Favorites' },
        ],
      },
    ],
  },
  {
    id: 'movies',
    label: 'Movies',
    icon: 'film',
    permission: read,
    groups: [
      {
        items: [
          { path: 'movies', label: 'All Movies' },
          { path: 'movies/recent', label: 'Recently Added', title: 'Recently added movies' },
          { path: 'movies/unwatched', label: 'Unwatched', title: 'Unwatched movies' },
          { path: 'movies/favorites', label: 'Favorites', title: 'Favorite movies' },
        ],
      },
    ],
  },
  {
    id: 'tv',
    label: 'TV Shows',
    icon: 'tv',
    permission: read,
    groups: [
      {
        items: [
          { path: 'tv', label: 'All Shows', title: 'TV Shows' },
          { path: 'tv/continuing', label: 'Continuing', title: 'Continuing shows' },
          { path: 'tv/unwatched', label: 'Unwatched', title: 'Unwatched shows' },
          { path: 'tv/favorites', label: 'Favorites', title: 'Favorite shows' },
        ],
      },
    ],
  },
  {
    id: 'search',
    label: 'Search',
    icon: 'search',
    permission: read,
    groups: [{ items: [{ path: 'search', label: 'Search' }] }],
  },
  {
    id: 'jobs',
    label: 'Jobs',
    icon: 'jobs',
    permission: transcode,
    groups: [
      {
        items: [
          { path: 'jobs', label: 'Active', title: 'Active jobs' },
          { path: 'jobs/queued', label: 'Queued', title: 'Queued jobs' },
          { path: 'jobs/history', label: 'History', title: 'Job history' },
          { path: 'jobs/failed', label: 'Failed', title: 'Failed jobs' },
        ],
      },
      {
        label: 'Workers',
        items: [
          { path: 'jobs/workers', label: 'Workers', permission: manage },
          { path: 'jobs/pools', label: 'Worker Pools', permission: manage },
        ],
      },
      {
        label: 'Configuration',
        items: [
          { path: 'jobs/profiles', label: 'Transcode Profiles' },
          { path: 'jobs/capabilities', label: 'Capabilities' },
        ],
      },
    ],
  },
  {
    id: 'admin',
    label: 'Admin',
    icon: 'settings',
    permission: manage,
    groups: [
      {
        items: [
          { path: 'admin/libraries', label: 'Libraries' },
          { path: 'admin/storage', label: 'Storage' },
          { path: 'admin/streams', label: 'Active Streams' },
          { path: 'admin/users', label: 'Users' },
        ],
      },
      {
        label: 'System',
        items: [
          { path: 'admin/settings', label: 'Server Settings' },
          { path: 'admin/health', label: 'Health' },
          { path: 'admin/api-keys', label: 'API Keys' },
          { path: 'admin/export', label: 'Export / Import' },
        ],
      },
    ],
  },
];

/** The sections and items that a user who can do these sees. */
export function visibleSections(can: (permission: Permission) => boolean): Section[] {
  const allowed = (entry: { permission?: Permission }) =>
    entry.permission === undefined || can(entry.permission);
  return SECTIONS.filter(allowed).map((section) => ({
    ...section,
    groups: section.groups
      .map((group) => ({ ...group, items: group.items.filter(allowed) }))
      .filter((group) => group.items.length > 0),
  }));
}

/** The section that a URL is in. */
export function sectionOf(url: string): string {
  const [first] = url.split(/[?#]/)[0].split('/').filter(Boolean);
  return SECTIONS.some((s) => s.id === first) ? first : 'home';
}
