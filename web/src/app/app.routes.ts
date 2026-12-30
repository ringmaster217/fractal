import { type Route, type Routes } from '@angular/router';
import { Permission } from '@gen/fractal/v1/user_pb';

import { permitted, setupPage, signedIn, signInPage } from './core/auth/guards';
import { Placeholder } from './pages/placeholder';
import { SECTIONS } from './shell/nav';

const home = () => import('./pages/library/home').then((m) => m.Home);
const homeList = () => import('./pages/library/home-list').then((m) => m.HomeList);
const library = () => import('./pages/library/library').then((m) => m.Library);

const search = () => import('./pages/search/search').then((m) => m.Search);
const jobs = () => import('./pages/jobs/jobs').then((m) => m.Jobs);
const workers = () => import('./pages/workers/workers').then((m) => m.Workers);
const pools = () => import('./pages/workers/pools').then((m) => m.Pools);
const capabilities = () => import('./pages/workers/capabilities').then((m) => m.Capabilities);
const profileList = () => import('./pages/profiles/profiles').then((m) => m.Profiles);
const libraries = () => import('./pages/admin/libraries').then((m) => m.Libraries);
const storageList = () => import('./pages/admin/storage-list').then((m) => m.StorageList);
const streams = () => import('./pages/admin/streams').then((m) => m.Streams);
const users = () => import('./pages/admin/users').then((m) => m.Users);
const settings = () => import('./pages/admin/settings').then((m) => m.SettingsPage);
const health = () => import('./pages/admin/health').then((m) => m.HealthPage);
const exportPage = () => import('./pages/admin/export').then((m) => m.ExportPage);
const apiKeys = () => import('./pages/admin/api-keys').then((m) => m.ApiKeys);

/** The pages that exist, by the path the panel lists them at. */
const BUILT: Record<string, Pick<Route, 'loadComponent' | 'data' | 'canDeactivate'>> = {
  '': { loadComponent: home },
  search: { loadComponent: search },
  'jobs/workers': { loadComponent: workers },
  'jobs/pools': { loadComponent: pools },
  'jobs/capabilities': { loadComponent: capabilities },
  'jobs/profiles': { loadComponent: profileList },
  'admin/libraries': { loadComponent: libraries },
  'admin/storage': { loadComponent: storageList },
  'admin/streams': { loadComponent: streams },
  'admin/users': { loadComponent: users },
  'admin/api-keys': { loadComponent: apiKeys },
  'admin/health': { loadComponent: health },
  'admin/export': { loadComponent: exportPage },
  'admin/settings': {
    loadComponent: settings,
    canDeactivate: [(page: { mayLeave: () => boolean | Promise<boolean> }) => page.mayLeave()],
  },
  ...Object.fromEntries(
    (['active', 'queued', 'history', 'failed'] as const).map((view) => [
      view === 'active' ? 'jobs' : `jobs/${view}`,
      { loadComponent: jobs, data: { view } },
    ]),
  ),
  ...Object.fromEntries(
    (['continue', 'next-up', 'recent', 'favorites'] as const).map((view) => [
      `home/${view}`,
      { loadComponent: homeList, data: { view } },
    ]),
  ),
  ...Object.fromEntries(
    (['movies', 'tv'] as const).flatMap((kind) =>
      (['all', 'recent', 'unwatched', 'continuing', 'favorites'] as const).map((view) => [
        view === 'all' ? kind : `${kind}/${view}`,
        { loadComponent: library, data: { kind, view } },
      ]),
    ),
  ),
};

/** A route for every page the panel lists, a placeholder until it is built. */
const pages: Route[] = SECTIONS.flatMap((section) =>
  section.groups.flatMap((group) =>
    group.items.map((item) => ({
      path: item.path,
      pathMatch: 'full' as const,
      title: item.title ?? item.label,
      ...(BUILT[item.path] ?? { component: Placeholder }),
      canActivate: [section.permission, item.permission]
        .filter((permission) => permission !== undefined)
        .map(permitted),
    })),
  ),
);

/** The pages of one title or person, which the panel does not list. */
const titles: Route[] = [
  {
    path: 'movies/:movie',
    title: 'Movie',
    loadComponent: () => import('./pages/detail/movie').then((m) => m.MoviePage),
  },
  {
    path: 'tv/:show',
    title: 'TV Show',
    loadComponent: () => import('./pages/detail/show').then((m) => m.ShowPage),
  },
  {
    path: 'episodes/:episode',
    title: 'Episode',
    loadComponent: () => import('./pages/detail/episode').then((m) => m.EpisodePage),
  },
  {
    path: 'people/:person',
    title: 'Person',
    loadComponent: () => import('./pages/detail/person').then((m) => m.PersonPage),
  },
].map((route) => ({ ...route, canActivate: [permitted(Permission.LIBRARY_READ)] }));

/** The page of one transcode job: after the panel's pages, which share its prefix. */
const job: Route = {
  path: 'jobs/:job',
  title: 'Job',
  canActivate: [permitted(Permission.TRANSCODE_MANAGE)],
  loadComponent: () => import('./pages/jobs/job-page').then((m) => m.JobPage),
};

const worker: Route = {
  path: 'jobs/workers/:worker',
  title: 'Worker',
  canActivate: [permitted(Permission.SERVER_MANAGE)],
  loadComponent: () => import('./pages/workers/worker-page').then((m) => m.WorkerPage),
};

const profileEditor = () => import('./pages/profiles/profile-editor').then((m) => m.ProfileEditor);

/** One transcode profile, and the page that makes one. */
const profiles: Route[] = [
  { path: 'jobs/profiles/:profile', title: 'Transcode Profile', loadComponent: profileEditor },
  { path: 'jobs/add-profile', title: 'New Profile', loadComponent: profileEditor },
].map((route) => ({ ...route, canActivate: [permitted(Permission.TRANSCODE_MANAGE)] }));

const storagePage: Route = {
  path: 'admin/storage/:location',
  title: 'Storage Location',
  canActivate: [permitted(Permission.SERVER_MANAGE)],
  loadComponent: () => import('./pages/admin/storage-page').then((m) => m.StoragePage),
};

const userPage: Route = {
  path: 'admin/users/:user',
  title: 'User',
  canActivate: [permitted(Permission.SERVER_MANAGE)],
  loadComponent: () => import('./pages/admin/user-page').then((m) => m.UserPage),
};

const account: Route = {
  path: 'account',
  title: 'Account',
  loadComponent: () => import('./pages/account/account').then((m) => m.Account),
};

/** Set by the build: false in production, where the page is left out. */
declare const ngDevMode: unknown;

const development: Route[] =
  typeof ngDevMode === 'undefined' || ngDevMode
    ? [
        {
          path: 'showcase',
          title: 'Components',
          loadComponent: () => import('./pages/showcase').then((m) => m.Showcase),
        },
      ]
    : [];

export const routes: Routes = [
  {
    path: 'setup',
    title: 'Set up',
    canActivate: [setupPage],
    loadComponent: () => import('./pages/setup').then((m) => m.Setup),
  },
  {
    path: 'sign-in',
    title: 'Sign in',
    canActivate: [signInPage],
    loadComponent: () => import('./pages/sign-in').then((m) => m.SignIn),
  },
  {
    path: '',
    canActivate: [signedIn],
    loadComponent: () => import('./shell/shell').then((m) => m.Shell),
    children: [
      ...pages,
      ...titles,
      ...profiles,
      job,
      worker,
      storagePage,
      userPage,
      account,
      ...development,
      { path: 'admin', redirectTo: 'admin/libraries', pathMatch: 'full' },
      { path: '**', redirectTo: '' },
    ],
  },
];
