import { Component, computed, inject, input } from '@angular/core';
import { Router } from '@angular/router';

import { Tabs, type Tab } from '../../shared/tabs';
import { ApiKeyList } from '../admin/api-key-list';
import { About } from './about';
import { Devices } from './devices';
import { Preferences } from './preferences';
import { Profile } from './profile';
import { YourData } from './your-data';

export const ACCOUNT_TABS: Tab[] = [
  { id: 'profile', label: 'Profile' },
  { id: 'preferences', label: 'Preferences' },
  { id: 'devices', label: 'Devices' },
  { id: 'keys', label: 'API keys' },
  { id: 'data', label: 'Your data' },
  { id: 'about', label: 'About' },
];

/** What a user sees to about themselves. */
@Component({
  selector: 'app-account',
  imports: [About, ApiKeyList, Devices, Preferences, Profile, Tabs, YourData],
  template: `
    <div class="border-b border-line bg-card px-5 pt-3">
      <h1 class="mb-1 text-sm font-semibold">Account</h1>
      <app-tabs
        #tabList
        label="Account"
        [tabs]="tabs"
        [selected]="selected()"
        (selectedChange)="choose($event)"
      />
    </div>
    <div
      class="p-5"
      role="tabpanel"
      [id]="tabList.panelId(selected())"
      [attr.aria-labelledby]="tabList.tabId(selected())"
    >
      @switch (selected()) {
        @case ('profile') {
          <app-account-profile />
        }
        @case ('preferences') {
          <app-account-preferences />
        }
        @case ('devices') {
          <app-account-devices />
        }
        @case ('keys') {
          <div class="-mx-5 -mt-3">
            <app-api-key-list user="me" [own]="true" />
          </div>
        }
        @case ('data') {
          <app-account-data />
        }
        @case ('about') {
          <app-about />
        }
      }
    </div>
  `,
})
export class Account {
  private readonly router = inject(Router);

  /** The query parameter. */
  readonly tab = input<string>();

  protected readonly tabs = ACCOUNT_TABS;
  protected readonly selected = computed(() =>
    ACCOUNT_TABS.some((t) => t.id === this.tab()) ? this.tab()! : 'profile',
  );

  protected choose(tab: string): void {
    void this.router.navigate([], { queryParams: { tab }, replaceUrl: true });
  }
}
