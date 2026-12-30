import { CdkMenu, CdkMenuItem, CdkMenuTrigger } from '@angular/cdk/menu';
import { Component, computed, DestroyRef, effect, inject, signal, untracked } from '@angular/core';
import { toSignal } from '@angular/core/rxjs-interop';
import { NavigationEnd, Router, RouterLink, RouterLinkActive, RouterOutlet } from '@angular/router';
import { Permission, Role } from '@gen/fractal/v1/user_pb';
import { filter, map } from 'rxjs';

import { errorMessage } from '../core/api/errors';
import { Auth } from '../core/auth/auth';
import { Events } from '../core/events';
import { ListMemory } from '../core/list-memory';
import { Server } from '../core/server';
import { throttle } from '../pages/library/live';
import { Player } from '../player/player';
import { PlayerView } from '../player/player-view';
import { Avatar } from '../shared/avatar';
import { Icon } from '../shared/icon';
import { Logo } from '../shared/logo';
import { Bell } from './bell';
import { Counts } from './counts';
import { HealthDot } from './health-dot';
import { sectionOf, visibleSections } from './nav';
import { Notices } from './notices';
import { SearchBox } from './search-box';

const COUNT_AGAIN_AFTER_MS = 3000;

/** The rail, the panel and the top bar around every page. */
@Component({
  selector: 'app-shell',
  imports: [
    Avatar,
    Bell,
    CdkMenu,
    CdkMenuItem,
    CdkMenuTrigger,
    HealthDot,
    Icon,
    Logo,
    PlayerView,
    RouterLink,
    RouterLinkActive,
    RouterOutlet,
    SearchBox,
  ],
  templateUrl: './shell.html',
  host: {
    class: 'flex h-dvh overflow-hidden',
    // Room for the player's bar.
    '[class.pb-16]': 'player.mini()',
    '(document:keydown.escape)': 'panelOpen.set(false)',
  },
})
export class Shell {
  private readonly auth = inject(Auth);
  private readonly router = inject(Router);
  private readonly lists = inject(ListMemory);
  protected readonly server = inject(Server);
  protected readonly player = inject(Player);
  protected readonly counts = inject(Counts).counts;
  /** Made with the shell, so that it listens from the start. */
  protected readonly notices = inject(Notices).possible;
  protected readonly accountMenu = [
    { tab: 'profile', label: 'Account' },
    { tab: 'preferences', label: 'Preferences' },
    { tab: 'devices', label: 'Devices' },
    { tab: 'keys', label: 'API keys' },
    { tab: 'about', label: 'About Fractal' },
  ];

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

  protected readonly manages = computed(() => this.auth.can(Permission.SERVER_MANAGE));
  protected readonly canSearch = computed(() => this.auth.can(Permission.LIBRARY_READ));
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
    this.count();
    // Signed out here or elsewhere, there is nothing to go on playing.
    inject(DestroyRef).onDestroy(() => void this.player.close());
  }

  /** Keeps the numbers of the section on show. */
  private count(): void {
    const counts = inject(Counts);
    const events = inject(Events);
    const shown = computed(() => (this.user() ? this.section()?.id : undefined));
    const again = throttle(
      () => void counts.load(shown() ?? ''),
      COUNT_AGAIN_AFTER_MS,
      inject(DestroyRef),
    );
    effect(() => {
      const section = shown();
      untracked(() => void counts.load(section ?? ''));
    });
    effect((onCleanup) => {
      if (shown() === 'jobs' && this.auth.can(Permission.TRANSCODE_MANAGE)) {
        onCleanup(
          untracked(() => events.watch(['transcodeJobs'], { resync: again, event: again })),
        );
      }
    });
    effect((onCleanup) => {
      const user = this.user();
      if (user && this.auth.can(Permission.LIBRARY_READ)) {
        // A change to a title alters no count; an arrival, a removal or
        // something watched does.
        onCleanup(
          untracked(() =>
            events.watch(['catalog', `users/${user.id}/watchStates`], {
              resync: again,
              event: (e) => {
                if (e.resourceType === 'WatchState' || e.type !== 'RESOURCE_UPDATED') {
                  again();
                }
              },
            }),
          ),
        );
      }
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
    this.lists.forget();
    // While there is still a token to say so with.
    await this.player.close();
    await this.auth.signOut();
    await this.router.navigateByUrl('/sign-in');
  }
}
