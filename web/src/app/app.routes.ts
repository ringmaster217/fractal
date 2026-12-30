import { type Route, type Routes } from '@angular/router';

import { permitted, setupPage, signedIn, signInPage } from './core/auth/guards';
import { Placeholder } from './pages/placeholder';
import { SECTIONS } from './shell/nav';

/** A route for every page the panel lists; later pages replace the placeholders. */
const pages: Route[] = SECTIONS.flatMap((section) =>
  section.groups.flatMap((group) =>
    group.items.map((item) => ({
      path: item.path,
      pathMatch: 'full' as const,
      title: item.title ?? item.label,
      component: Placeholder,
      canActivate: [section.permission, item.permission]
        .filter((permission) => permission !== undefined)
        .map(permitted),
    })),
  ),
);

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
      { path: 'admin', redirectTo: 'admin/libraries', pathMatch: 'full' },
      { path: '**', redirectTo: '' },
    ],
  },
];
