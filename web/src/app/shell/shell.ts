import { CdkMenu, CdkMenuItem, CdkMenuTrigger } from '@angular/cdk/menu';
import { Component, computed, effect, inject, signal } from '@angular/core';
import { toSignal } from '@angular/core/rxjs-interop';
import { NavigationEnd, Router, RouterLink, RouterLinkActive, RouterOutlet } from '@angular/router';
import { Role } from '@gen/fractal/v1/user_pb';
import { filter, map } from 'rxjs';

import { errorMessage } from '../core/api/errors';
import { Auth } from '../core/auth/auth';
import { Server } from '../core/server';
import { Avatar } from '../shared/avatar';
import { Icon } from '../shared/icon';
import { Logo } from '../shared/logo';
import { sectionOf, visibleSections } from './nav';

/** The rail, the panel and the top bar around every page. */
@Component({
  selector: 'app-shell',
  imports: [
    Avatar,
    CdkMenu,
    CdkMenuItem,
    CdkMenuTrigger,
    Icon,
    Logo,
    RouterLink,
    RouterLinkActive,
    RouterOutlet,
  ],
  templateUrl: './shell.html',
  host: {
    class: 'flex h-dvh overflow-hidden',
    '(document:keydown.escape)': 'panelOpen.set(false)',
  },
})
export class Shell {
  private readonly auth = inject(Auth);
  private readonly router = inject(Router);
  protected readonly server = inject(Server);

  protected readonly user = this.auth.user;
  protected readonly signedIn = this.auth.signedIn;
  /** The panel, on screens too narrow to keep it beside the page. */
  protected readonly panelOpen = signal(false);
  protected readonly loadError = signal('');

  private readonly url = toSignal(
    this.router.events.pipe(
      filter((e) => e instanceof NavigationEnd),
      map((e) => e.urlAfterRedirects),
    ),
    { initialValue: this.router.url },
  );

  protected readonly sections = computed(() => visibleSections((p) => this.auth.can(p)));
  protected readonly section = computed(() => {
    const id = sectionOf(this.url());
    return this.sections().find((s) => s.id === id) ?? this.sections()[0];
  });

  protected readonly name = computed(() => this.user()?.displayName || this.user()?.username || '');
  protected readonly role = computed(() => {
    const role = this.user()?.role;
    return role ? Role[role].charAt(0) + Role[role].slice(1).toLowerCase() : '';
  });

  constructor() {
    void this.server.load().catch(() => undefined);
    effect(() => {
      this.url();
      this.panelOpen.set(false);
    });
  }

  protected async retry(): Promise<void> {
    this.loadError.set('');
    try {
      await this.auth.loadUser();
      await this.server.load();
    } catch (error) {
      this.loadError.set(errorMessage(error));
    }
  }

  protected async signOut(): Promise<void> {
    await this.auth.signOut();
    await this.router.navigateByUrl('/sign-in');
  }
}
