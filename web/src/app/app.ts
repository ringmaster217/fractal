import { Component, effect, inject } from '@angular/core';
import { Router, RouterOutlet } from '@angular/router';

import { Tokens } from './core/auth/tokens';
import { ToastList } from './shared/toasts';

@Component({
  imports: [RouterOutlet, ToastList],
  selector: 'app-root',
  template: '<router-outlet /><app-toasts />',
})
export class App {
  constructor() {
    const router = inject(Router);
    const tokens = inject(Tokens);
    let user = tokens.credentials()?.userId;
    // The session can end, or change hands, in another tab or on the server.
    effect(() => {
      const next = tokens.credentials()?.userId;
      const previous = user;
      user = next;
      if (previous && !next && !tokens.leaving && !router.url.startsWith('/sign-in')) {
        void router.navigate(['/sign-in'], { queryParams: { redirect: router.url } });
      } else if (previous && next && previous !== next) {
        window.location.assign('/');
      }
    });
  }
}
