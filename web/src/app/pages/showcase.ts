import { Component, inject, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { create } from '@bufbuild/protobuf';
import { type Image, ImageSchema } from '@gen/fractal/v1/image_pb';

import { Avatar } from '../shared/avatar';
import { BackdropCard, PosterCard } from '../shared/cards';
import { Dialogs } from '../shared/dialog';
import { Actions } from '../shared/menu';
import { PathPicker, PathPurpose } from '../shared/path-picker';
import { Progress } from '../shared/progress';
import { StateTag } from '../shared/state-tag';
import { Tabs } from '../shared/tabs';
import { Toasts } from '../shared/toasts';
import { Toggle } from '../shared/toggle';

/** Every shared component, to look at while developing. Not in production. */
@Component({
  selector: 'app-showcase',
  imports: [
    Actions,
    Avatar,
    BackdropCard,
    FormsModule,
    PathPicker,
    PosterCard,
    Progress,
    StateTag,
    Tabs,
    Toggle,
  ],
  template: `
    <div class="mx-auto flex max-w-3xl flex-col gap-6 p-6">
      <h1 class="text-base font-semibold">Components</h1>

      <section class="flex flex-wrap items-center gap-2">
        <button type="button" class="btn btn-primary">Primary</button>
        <button type="button" class="btn">Secondary</button>
        <button type="button" class="btn btn-ghost">Ghost</button>
        <button type="button" class="btn btn-danger">Delete</button>
        <button type="button" class="btn btn-primary" disabled>Disabled</button>
        <app-actions
          [actions]="[
            { id: 'edit', label: 'Edit' },
            { id: 'scan', label: 'Scan', disabled: true },
            { id: 'delete', label: 'Delete', danger: true },
          ]"
          (chosen)="toasts.show('Chose ' + $event)"
        />
      </section>

      <section class="grid gap-3 sm:grid-cols-2">
        <label class="field">
          <span class="field-label">Text</span>
          <input class="input" placeholder="Placeholder" />
        </label>
        <label class="field">
          <span class="field-label">Select</span>
          <select class="input">
            <option>One</option>
            <option>Two</option>
          </select>
        </label>
        <label class="field">
          <span class="field-label">Invalid</span>
          <input class="input" aria-invalid="true" value="nope" />
          <span class="field-error">That will not do.</span>
        </label>
        <app-path-picker label="Folder" [purpose]="purpose" [(ngModel)]="path" />
      </section>

      <section class="flex flex-wrap items-center gap-4">
        <app-toggle [(checked)]="on">Enabled</app-toggle>
        <app-avatar name="Aaron" />
        <app-avatar name="Clara" [size]="32" />
        @for (state of states; track state) {
          <app-state-tag [state]="state" />
        }
      </section>

      <section class="flex flex-col gap-2">
        <app-progress label="Encoding" [value]="62" />
        <app-progress label="Starting" />
      </section>

      <section>
        <app-tabs
          #tabs
          label="Sections"
          [tabs]="[
            { id: 'one', label: 'One' },
            { id: 'two', label: 'Two' },
          ]"
          [(selected)]="tab"
        />
        <div role="tabpanel" class="py-3" [id]="tabs.panelId(tab())">Panel {{ tab() }}</div>
      </section>

      <section class="flex gap-2">
        <button type="button" class="btn" (click)="confirm()">Confirm…</button>
        <button type="button" class="btn" (click)="toasts.show('Saved.', 'success')">
          Success
        </button>
        <button type="button" class="btn" (click)="toasts.show('It failed.', 'error')">
          Error
        </button>
      </section>

      <section class="grid grid-cols-4 gap-4">
        <app-poster-card
          title="Poor Things"
          meta="2023"
          link="/showcase"
          [image]="poster"
          [progress]="40"
          [badges]="[{ text: 'STALE', tone: 'warn' }]"
          [playable]="true"
        />
        <app-poster-card title="No poster" meta="2024" link="/showcase" />
        <app-backdrop-card
          class="col-span-2"
          title="Breaking Bad"
          subtitle="S01E05 · Gray Matter"
          note="26 min left"
          link="/showcase"
          [progress]="45"
          [playable]="true"
        />
      </section>

      <section class="card overflow-hidden">
        <table class="table">
          <thead>
            <tr>
              <th scope="col">Name</th>
              <th scope="col">State</th>
            </tr>
          </thead>
          <tbody>
            <tr>
              <td>Built-in worker</td>
              <td><app-state-tag state="IDLE" /></td>
            </tr>
          </tbody>
        </table>
      </section>
    </div>
  `,
})
export class Showcase {
  protected readonly toasts = inject(Toasts);
  private readonly dialogs = inject(Dialogs);

  protected readonly purpose = PathPurpose.LIBRARY;
  protected path = '';
  protected on = true;
  protected readonly tab = signal('one');
  protected readonly states = ['RUNNING', 'QUEUED', 'SUCCEEDED', 'FAILED', 'NOT_TRANSCODED'];
  /** A picture that is not there, to show the placeholder. */
  protected readonly poster: Image = create(ImageSchema, {
    path: '/v1/images/missing',
    blurhash: 'LEHV6nWB2yk8pyo0adR*.7kCMdnj',
    dominantColor: '#4a5568',
  });

  protected async confirm(): Promise<void> {
    const yes = await this.dialogs.confirm({
      title: 'Delete the library?',
      message: 'Its films leave the catalog. The files stay.',
      confirm: 'Delete',
      danger: true,
    });
    this.toasts.show(yes ? 'Deleted.' : 'Kept.');
  }
}
