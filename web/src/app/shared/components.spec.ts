import { Component, signal } from '@angular/core';
import { type ComponentFixture, TestBed } from '@angular/core/testing';
import { FormsModule } from '@angular/forms';
import { create } from '@bufbuild/protobuf';
import { ImageSchema } from '@gen/fractal/v1/image_pb';
import { vi } from 'vitest';

import { error, FakeServer } from '../../testing/server';
import { Dialogs } from './dialog';
import { AppImage, ImageAccess, imageSize } from './image';
import { Actions } from './menu';
import { PathPicker, PathPurpose } from './path-picker';
import { Tabs } from './tabs';
import { Toasts } from './toasts';
import { Toggle } from './toggle';

/** A key as the CDK reads it. */
function press(target: Element, key: string, keyCode: number): void {
  const event = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true });
  Object.defineProperty(event, 'keyCode', { value: keyCode });
  target.dispatchEvent(event);
}

async function settle(fixture: ComponentFixture<unknown>): Promise<void> {
  for (let i = 0; i < 3; i++) {
    await new Promise((resolve) => setTimeout(resolve));
    await fixture.whenStable();
  }
}

function render<T>(component: new () => T) {
  const fixture = TestBed.createComponent(component);
  document.body.appendChild(fixture.nativeElement as HTMLElement);
  fixture.detectChanges();
  return { fixture, element: fixture.nativeElement as HTMLElement };
}

afterEach(() => {
  TestBed.resetTestingModule();
  document.body.innerHTML = '';
});

describe('Tabs', () => {
  @Component({
    imports: [Tabs],
    template: `<app-tabs
      label="Parts"
      [tabs]="[
        { id: 'a', label: 'A' },
        { id: 'b', label: 'B' },
        { id: 'c', label: 'C' },
      ]"
      [(selected)]="tab"
    />`,
  })
  class Host {
    readonly tab = signal('a');
  }

  it('moves with the arrow keys, taking focus along', async () => {
    const { fixture, element } = render(Host);
    const tabs = [...element.querySelectorAll<HTMLElement>('[role=tab]')];
    // Only the chosen tab is in the tab order.
    expect(tabs.map((t) => t.tabIndex)).toEqual([0, -1, -1]);
    for (const [from, key, to] of [
      [0, 'ArrowRight', 1],
      [1, 'End', 2],
      [2, 'ArrowRight', 0],
      [0, 'ArrowLeft', 2],
      [2, 'Home', 0],
    ] as const) {
      press(tabs[from], key, 0);
      await fixture.whenStable();
      expect(document.activeElement).toBe(tabs[to]);
      expect(tabs[to].getAttribute('aria-selected')).toBe('true');
      expect(fixture.componentInstance.tab()).toBe('abc'[to]);
    }
  });
});

describe('Toggle', () => {
  @Component({
    imports: [FormsModule, Toggle],
    template: `<app-toggle [(ngModel)]="on">Enabled</app-toggle>`,
  })
  class Host {
    on = false;
  }

  it('is a switch that a form can bind', async () => {
    const { fixture, element } = render(Host);
    await settle(fixture);
    const button = element.querySelector('button')!;
    expect(button.getAttribute('role')).toBe('switch');
    expect(button.getAttribute('aria-checked')).toBe('false');
    expect(button.textContent).toContain('Enabled');
    // A button: space and Enter click it.
    button.click();
    await settle(fixture);
    expect(button.getAttribute('aria-checked')).toBe('true');
    expect(fixture.componentInstance.on).toBe(true);
  });
});

describe('Actions menu', () => {
  @Component({
    imports: [Actions],
    template: `<app-actions
      [actions]="[
        { id: 'edit', label: 'Edit' },
        { id: 'delete', label: 'Delete', danger: true },
      ]"
      (chosen)="chosen = $event"
    />`,
  })
  class Host {
    chosen = '';
  }

  const items = () => [...document.querySelectorAll<HTMLElement>('[role=menuitem]')];

  it('opens, moves and closes by keyboard, giving focus back', async () => {
    const { fixture, element } = render(Host);
    const trigger = element.querySelector('button')!;
    expect(trigger.getAttribute('aria-label')).toBe('Actions');
    trigger.focus();
    press(trigger, 'Enter', 13);
    await settle(fixture);
    expect(trigger.getAttribute('aria-expanded')).toBe('true');
    expect(document.activeElement).toBe(items()[0]);
    press(items()[0], 'ArrowDown', 40);
    await settle(fixture);
    expect(document.activeElement).toBe(items()[1]);
    press(items()[1], 'Escape', 27);
    await settle(fixture);
    expect(items()).toHaveLength(0);
    expect(document.activeElement).toBe(trigger);

    trigger.click();
    await settle(fixture);
    items()[1].click();
    expect(fixture.componentInstance.chosen).toBe('delete');
  });
});

describe('Confirm dialog', () => {
  @Component({ template: '<button type="button">Delete…</button>' })
  class Host {}

  const question = { title: 'Delete?', message: 'For good.', confirm: 'Delete', danger: true };

  it('holds focus, and gives it back when Escape closes it', async () => {
    const { fixture, element } = render(Host);
    const opener = element.querySelector('button')!;
    opener.focus();
    const answer = TestBed.inject(Dialogs).confirm(question);
    await settle(fixture);
    const dialog = document.querySelector('[role=dialog]')!;
    expect(dialog.getAttribute('aria-modal')).toBe('true');
    const title = dialog.getAttribute('aria-labelledby')!;
    expect(document.getElementById(title)?.textContent).toBe('Delete?');
    expect(dialog.contains(document.activeElement)).toBe(true);

    press(document.activeElement!, 'Escape', 27);
    await expect(answer).resolves.toBe(false);
    await settle(fixture);
    expect(document.querySelector('[role=dialog]')).toBeNull();
    expect(document.activeElement).toBe(opener);
  });

  it('answers yes only to the confirm button', async () => {
    const { fixture } = render(Host);
    const answer = TestBed.inject(Dialogs).confirm(question);
    await settle(fixture);
    [...document.querySelectorAll<HTMLButtonElement>('[role=dialog] button')]
      .find((b) => b.textContent?.trim() === 'Delete')!
      .click();
    await expect(answer).resolves.toBe(true);
  });
});

describe('Toasts', () => {
  afterEach(() => vi.useRealTimers());

  it('go away by themselves, unless they are errors or being read', () => {
    vi.useFakeTimers();
    const toasts = TestBed.inject(Toasts);
    toasts.show('saved', 'success');
    const failed = toasts.show('failed', 'error');
    const held = toasts.show('reading');
    toasts.hold(held);
    vi.advanceTimersByTime(60_000);
    expect(toasts.list().map((t) => t.message)).toEqual(['failed', 'reading']);
    toasts.resume(held, 'info');
    vi.advanceTimersByTime(5000);
    toasts.dismiss(failed);
    expect(toasts.list()).toEqual([]);
  });
});

describe('AppImage', () => {
  @Component({
    imports: [AppImage],
    template: `<app-image [image]="image" alt="Heat" [width]="180" />`,
  })
  class Host {
    readonly image = create(ImageSchema, { path: '/v1/images/img_1', dominantColor: '#123456' });
  }

  let server: FakeServer;

  beforeEach(() => {
    server = new FakeServer().signedIn();
    TestBed.configureTestingModule({ providers: server.providers() });
    URL.createObjectURL = vi.fn(() => 'blob:picture');
    URL.revokeObjectURL = vi.fn();
  });

  it('asks for the size it is shown at', async () => {
    const { fixture, element } = render(Host);
    await settle(fixture);
    expect(element.querySelector('img')?.getAttribute('src')).toBe('/v1/images/img_1?size=w185');
    expect(imageSize(180, 2)).toBe('w500');
    expect(imageSize(2000)).toBe('original');
  });

  it('fetches with the token when the server refuses a plain request', async () => {
    server.on('GET /v1/images/img_1', (call) =>
      call.token ? { body: 'pixels' } : { status: 401, body: '' },
    );
    const { fixture, element } = render(Host);
    await settle(fixture);
    element.querySelector('img')!.dispatchEvent(new Event('error'));
    await settle(fixture);
    expect(element.querySelector('img')?.getAttribute('src')).toBe('blob:picture');
    expect(server.calls.map((c) => c.token)).toEqual([null, 'access-1']);
    // The next image does not try without.
    expect(TestBed.inject(ImageAccess).needsToken()).toBe(true);
    fixture.destroy();
    expect(URL.revokeObjectURL).toHaveBeenCalledWith('blob:picture');
  });

  it('shows the title of a picture that is not there', async () => {
    server.on('GET /v1/images/img_1', { status: 404, body: '' });
    const { fixture, element } = render(Host);
    await settle(fixture);
    element.querySelector('img')!.dispatchEvent(new Event('error'));
    await settle(fixture);
    expect(element.querySelector('img')).toBeNull();
    expect(element.querySelector('[role=img]')?.getAttribute('aria-label')).toBe('Heat');
    expect(TestBed.inject(ImageAccess).needsToken()).toBe(false);
  });
});

describe('PathPicker', () => {
  @Component({
    imports: [FormsModule, PathPicker],
    template: `<app-path-picker label="Folder" [purpose]="purpose" [(ngModel)]="path" />`,
  })
  class Host {
    readonly purpose = PathPurpose.STORAGE_LOCATION;
    path = '';
  }

  let server: FakeServer;

  beforeEach(() => {
    server = new FakeServer()
      .signedIn()
      .on('GET /v1/filesystem:validate', (call) => ({
        body:
          call.query.get('path') === '/media'
            ? {
                suitability: 'ERROR',
                issues: [
                  { code: 'CONTAINS_LIBRARY', severity: 'ERROR', message: 'A library is inside.' },
                ],
              }
            : { suitability: 'OK', totalBytes: '2000000000000', availableBytes: '500000000000' },
      }))
      .on('GET /v1/filesystem:listRoots', {
        body: { roots: [{ path: '/media', type: 'DIRECTORY', readable: true }] },
      })
      .on('GET /v1/filesystem:browse', {
        body: {
          path: '/media',
          entries: [{ name: 'cache', path: '/media/cache', type: 'DIRECTORY', readable: true }],
        },
      });
    TestBed.configureTestingModule({ providers: server.providers() });
  });

  const button = (name: string) =>
    [...document.querySelectorAll('button')].find((b) => b.textContent?.trim() === name)!;

  it('checks a typed path and says what is wrong with it', async () => {
    const { fixture, element } = render(Host);
    await settle(fixture);
    const input = element.querySelector('input')!;
    expect(element.querySelector('label')!.htmlFor).toBe(input.id);
    input.value = '/media';
    input.dispatchEvent(new Event('input'));
    await new Promise((resolve) => setTimeout(resolve, 450));
    await settle(fixture);
    expect(server.calls[0].query.get('purpose')).toBe('STORAGE_LOCATION');
    expect(element.textContent).toContain('A library is inside.');
    expect(input.getAttribute('aria-invalid')).toBe('true');
    expect(fixture.componentInstance.path).toBe('/media');
  });

  it('browses from the roots to a folder', async () => {
    const { fixture, element } = render(Host);
    await settle(fixture);
    button('Browse…').click();
    await settle(fixture);
    expect(button('Choose this folder').disabled).toBe(true);
    button('/media').click();
    await settle(fixture);
    // Focus stays in the list it was in.
    expect(document.activeElement?.textContent?.trim()).toBe('Up');
    button('cache').click();
    await settle(fixture);
    server.on('GET /v1/filesystem:browse', { status: 500, body: error(500, 'INTERNAL', 'broke') });
    button('Choose this folder').click();
    await settle(fixture);
    expect(fixture.componentInstance.path).toBe('/media');
    expect(element.querySelector('input')!.value).toBe('/media');
  });
});
