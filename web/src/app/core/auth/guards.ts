import { inject } from '@angular/core';
import { type CanActivateFn, Router, type UrlTree } from '@angular/router';
import { type Permission } from '@gen/fractal/v1/user_pb';

import { Server } from '../server';
import { ApiError } from '../api/errors';
import { Auth } from './auth';

/** Whether the server has no owner yet. False if it cannot be asked. */
async function setupRequired(server: Server): Promise<boolean> {
  try {
    return (await server.load()).setupRequired;
  } catch {
    return false;
  }
}

/** The first-run setup, which only a server with no owner has. */
export const setupPage: CanActivateFn = async () => {
  const router = inject(Router);
  return (await setupRequired(inject(Server))) || router.parseUrl('/');
};

export const signInPage: CanActivateFn = async () => {
  const router = inject(Router);
  const auth = inject(Auth);
  if (await setupRequired(inject(Server))) {
    return router.parseUrl('/setup');
  }
  return !auth.signedIn() || router.parseUrl('/');
};

/** Pages that need a user. */
export const signedIn: CanActivateFn = async (_route, state): Promise<boolean | UrlTree> => {
  const router = inject(Router);
  const auth = inject(Auth);
  const signIn = () =>
    router.createUrlTree(['/sign-in'], {
      queryParams: state.url === '/' ? {} : { redirect: state.url },
    });
  if (await setupRequired(inject(Server))) {
    return router.parseUrl('/setup');
  }
  if (!auth.signedIn()) {
    return signIn();
  }
  try {
    await auth.loadUser();
  } catch (error) {
    if (error instanceof ApiError && error.httpStatus === 401) {
      return signIn();
    }
    // The server cannot be reached: the shell says so and offers to retry.
  }
  return true;
};

/** A page that needs a permission, after signedIn. */
export function permitted(permission: Permission): CanActivateFn {
  return () => {
    const router = inject(Router);
    return inject(Auth).can(permission) || router.parseUrl('/');
  };
}
