import { Component, computed, inject, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { Router } from '@angular/router';
import { EmptySchema } from '@bufbuild/protobuf/wkt';
import { ListFilesystemRootsResponseSchema } from '@gen/fractal/v1/filesystem_pb';
import { Library_ContentType, LibrarySchema } from '@gen/fractal/v1/library_pb';
import { SettingsSchema } from '@gen/fractal/v1/settings_pb';
import { StorageLocationSchema } from '@gen/fractal/v1/storage_location_pb';

import { ApiClient, url } from '../core/api/client';
import { ApiError, errorMessage } from '../core/api/errors';
import { Auth } from '../core/auth/auth';
import { Server } from '../core/server';
import { Logo } from '../shared/logo';

/** A resource ID made from a name, for the resources whose clients choose one. */
export function slug(name: string, fallback: string): string {
  const id = name
    .normalize('NFKD')
    .toLowerCase()
    .replace(/[^a-z0-9 _-]/g, '')
    .trim()
    .replace(/[ _-]+/g, '-')
    .slice(0, 40);
  return /^[a-z0-9]/.test(id) ? id : fallback;
}

const STEPS = ['Owner account', 'Metadata', 'Storage', 'Library'];

/** First-run setup: the owner, then what the server needs to be of use. */
@Component({
  selector: 'app-setup',
  imports: [FormsModule, Logo],
  host: { class: 'flex min-h-dvh items-center justify-center p-4' },
  templateUrl: './setup.html',
})
export class Setup {
  private readonly api = inject(ApiClient);
  private readonly auth = inject(Auth);
  private readonly server = inject(Server);
  private readonly router = inject(Router);

  protected readonly steps = STEPS;
  /** The step shown, an index into steps. */
  protected readonly step = signal(0);
  protected readonly busy = signal(false);
  private readonly failure = signal<unknown>(null);
  protected readonly error = computed(() => {
    const failure = this.failure();
    if (!failure) {
      return '';
    }
    return typeof failure === 'string' ? failure : errorMessage(failure);
  });

  protected readonly owner = {
    serverName: '',
    username: '',
    displayName: '',
    password: '',
    confirm: '',
  };
  protected tmdbApiKey = '';
  protected readonly roots = signal<string[] | null>(null);
  protected readonly storage = { name: 'Media', path: '' };
  protected readonly library = {
    name: 'Movies',
    type: Library_ContentType.MOVIES,
    directory: '',
  };
  protected readonly types = [
    { value: Library_ContentType.MOVIES, label: 'Movies' },
    { value: Library_ContentType.TV_SHOWS, label: 'TV shows' },
  ];

  /** Whether the server objected to a field. */
  protected invalid(field: string): boolean {
    const failure = this.failure();
    return failure instanceof ApiError && failure.violation(field) !== undefined;
  }

  protected createOwner(): Promise<void> {
    const { confirm, ...owner } = this.owner;
    if (!owner.serverName || !owner.username || !owner.password) {
      this.failure.set('Enter a server name, a username and a password.');
      return Promise.resolve();
    }
    if (owner.password !== confirm) {
      this.failure.set('The passwords do not match.');
      return Promise.resolve();
    }
    return this.run(async () => {
      await this.auth.setup(owner);
      await this.server.load(true);
    });
  }

  protected saveKey(): Promise<void> {
    if (!this.tmdbApiKey) {
      this.failure.set('Enter a key, or skip this step.');
      return Promise.resolve();
    }
    return this.run(async () => {
      await this.api.patch(SettingsSchema, '/v1/settings', { tmdbApiKey: this.tmdbApiKey }, [
        'tmdbApiKey',
      ]);
    });
  }

  protected addStorage(): Promise<void> {
    const { name, path } = this.storage;
    if (!name || !path) {
      this.failure.set('Enter a name and a folder, or skip this step.');
      return Promise.resolve();
    }
    return this.run(async () => {
      await this.api.post(
        StorageLocationSchema,
        '/v1/storageLocations',
        {
          schema: StorageLocationSchema,
          value: { displayName: name, path, enabled: true, isDefault: true },
        },
        { query: { id: slug(name, 'storage') } },
      );
    });
  }

  protected addLibrary(): Promise<void> {
    const { name, type, directory } = this.library;
    if (!name || !directory) {
      this.failure.set('Enter a name and a folder, or skip this step.');
      return Promise.resolve();
    }
    const id = slug(name, 'library');
    return this.run(async () => {
      await this.api.post(
        LibrarySchema,
        '/v1/libraries',
        {
          schema: LibrarySchema,
          value: { displayName: name, contentType: type, directories: [directory], enabled: true },
        },
        { query: { id } },
      );
      try {
        await this.api.post(EmptySchema, url`/v1/libraries/${id}:scan`);
      } catch {
        // The library is there; it can be scanned later.
      }
    });
  }

  protected async next(): Promise<void> {
    this.failure.set(null);
    if (this.step() === STEPS.length - 1) {
      await this.router.navigateByUrl('/');
      return;
    }
    this.step.update((s) => s + 1);
    if (this.roots() === null && this.step() >= 2) {
      await this.loadRoots();
    }
  }

  private async loadRoots(): Promise<void> {
    try {
      const response = await this.api.get(
        ListFilesystemRootsResponseSchema,
        '/v1/filesystem:listRoots',
      );
      this.roots.set(response.roots.map((root) => root.path));
    } catch (error) {
      this.failure.set(error);
    }
  }

  /** Does a step's work, and moves on if it succeeds. */
  private async run(work: () => Promise<void>): Promise<void> {
    this.busy.set(true);
    this.failure.set(null);
    try {
      await work();
      await this.next();
    } catch (error) {
      this.failure.set(error);
    } finally {
      this.busy.set(false);
    }
  }
}
