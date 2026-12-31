import { DatePipe } from '@angular/common';
import { Component, computed, DestroyRef, inject, signal } from '@angular/core';
import { anyUnpack, timestampDate, type Timestamp } from '@bufbuild/protobuf/wkt';
import {
  Export_Scope as Scope,
  type Import,
  Import_Mode as Mode,
  Import_State as State,
  type ImportUser,
  ImportUser_Outcome as Outcome,
  ImportSchema,
  ListImportsResponseSchema,
} from '@gen/fractal/v1/export_pb';
import { OperationSchema } from '@gen/fractal/v1/operation_pb';
import { ListUsersResponseSchema, type User } from '@gen/fractal/v1/user_pb';

import { ApiClient } from '../../core/api/client';
import { ApiError, errorMessage } from '../../core/api/errors';
import { finished } from '../../core/api/operations';
import { Dialogs } from '../../shared/dialog';
import { StateTag } from '../../shared/state-tag';
import { described, SCOPES } from './transfer-data';
import { displayNameOf } from './user-data';

type Source = 'file' | 'url';

/** A path on the server as the file URI that names it. */
function fileUri(path: string): string {
  // A Windows path, C:\x or \\server\x, is written with slashes after one more.
  if (/^([A-Za-z]:|\\\\)/.test(path)) {
    path = path.replaceAll('\\', '/');
    path = path.startsWith('/') ? path : `/${path}`;
  }
  return `file://${path.split('/').map(encodeURIComponent).join('/')}`;
}

/**
 * Importing an archive: check it first, which writes nothing, read what would
 * happen, say who is who, and only then import.
 */
@Component({
  selector: 'app-import-panel',
  imports: [DatePipe, StateTag],
  templateUrl: './import-panel.html',
})
export class ImportPanel {
  private readonly api = inject(ApiClient);
  private readonly dialogs = inject(Dialogs);

  protected readonly scopes = SCOPES;
  protected readonly Mode = Mode;
  protected readonly counts = described;
  protected readonly name = displayNameOf;

  protected readonly source = signal<Source>('file');
  protected readonly location = signal('');
  protected readonly mode = signal(Mode.MERGE);
  protected readonly chosen = signal(new Set<Scope>(SCOPES.map((s) => s.value)));
  /** Archive user ID to the user here that it is. */
  private readonly mapping = signal(new Map<string, string>());

  protected readonly users = signal<User[]>([]);
  protected readonly past = signal<Import[]>([]);
  protected readonly report = signal<Import | null>(null);
  protected readonly result = signal<Import | null>(null);
  protected readonly busy = signal<'' | 'checking' | 'importing'>('');
  protected readonly error = signal('');
  /** The request the report answers. */
  private readonly checked = signal('');
  private gone = false;

  private readonly request = computed(() => {
    const location = this.location().trim();
    return {
      sourceUri: this.source() === 'file' && location ? fileUri(location) : location,
      mode: this.mode(),
      // Everything ticked is everything the archive has.
      scopes: this.chosen().size === SCOPES.length ? [] : [...this.chosen()].sort((a, b) => a - b),
      userIdMapping: Object.fromEntries([...this.mapping()].sort()),
    };
  });

  /** Whether what would be imported is what was checked. */
  protected readonly current = computed(
    () => this.checked() === JSON.stringify(this.request()) && !!this.report(),
  );

  constructor() {
    inject(DestroyRef).onDestroy(() => (this.gone = true));
    void this.loadPast();
    void this.loadUsers();
  }

  private async loadUsers(): Promise<void> {
    try {
      const response = await this.api.get(ListUsersResponseSchema, '/v1/users', {
        query: { pageSize: 500, orderBy: 'username' },
      });
      this.users.set(response.users);
    } catch (error) {
      this.error.set(errorMessage(error));
    }
  }

  private async loadPast(): Promise<void> {
    try {
      const response = await this.api.get(ListImportsResponseSchema, '/v1/imports', {
        query: { pageSize: 10 },
      });
      this.past.set(response.imports);
    } catch (error) {
      this.error.set(errorMessage(error));
    }
  }

  protected choose(source: Source): void {
    this.source.set(source);
    this.location.set('');
    this.forget();
  }

  /** A report about another archive says nothing of this one. */
  protected forget(): void {
    this.report.set(null);
    this.result.set(null);
    this.mapping.set(new Map());
    this.error.set('');
  }

  protected tick(scope: Scope, ticked: boolean): void {
    const next = new Set(this.chosen());
    if (ticked) {
      next.add(scope);
    } else {
      next.delete(scope);
    }
    this.chosen.set(next);
  }

  protected map(archiveId: string, local: string): void {
    const next = new Map(this.mapping());
    if (local) {
      next.set(archiveId, local);
    } else {
      next.delete(archiveId);
    }
    this.mapping.set(next);
  }

  protected mapped(archiveId: string): string {
    return this.mapping().get(archiveId) ?? '';
  }

  protected outcome(user: ImportUser): string {
    switch (user.outcome) {
      case Outcome.MATCHED: {
        const local = this.users().find((u) => u.id === user.localUserId);
        return `Goes to ${local ? displayNameOf(local) : user.localUserId}`;
      }
      case Outcome.CREATED:
        return 'A new account';
    }
    return 'Left out';
  }

  protected date(at: Timestamp | undefined): Date | null {
    return at ? timestampDate(at) : null;
  }

  protected state(run: Import): string {
    return State[run.state];
  }

  protected async check(event: Event): Promise<void> {
    event.preventDefault();
    this.result.set(null);
    if (!this.location().trim()) {
      this.error.set('Say where the archive is.');
      return;
    }
    if (!this.chosen().size) {
      this.error.set('Tick at least one thing to import.');
      return;
    }
    const request = this.request();
    const report = await this.run('checking', { ...request, validateOnly: true });
    if (report) {
      this.report.set(report);
      this.checked.set(report.state === State.SUCCEEDED ? JSON.stringify(request) : '');
    }
  }

  protected async import(): Promise<void> {
    if (!this.current()) {
      return;
    }
    const request = this.request();
    const replace = request.mode === Mode.REPLACE;
    const sure = await this.dialogs.confirm({
      title: replace ? 'Replace what is here with the archive’s?' : 'Import the archive?',
      message: replace
        ? 'Where the archive and this server differ, the archive wins: settings, accounts, ' +
          'watch history and more. This cannot be undone; export this server first.'
        : 'What the archive holds and this server does not is added. What is here stays.',
      confirm: replace ? 'Replace' : 'Import',
      danger: replace,
    });
    if (!sure) {
      return;
    }
    const result = await this.run('importing', request);
    if (result) {
      this.result.set(result);
      this.report.set(null);
      await Promise.all([this.loadPast(), this.loadUsers()]);
    }
  }

  private async run(
    what: 'checking' | 'importing',
    value: Record<string, unknown>,
  ): Promise<Import | null> {
    this.error.set('');
    this.busy.set(what);
    try {
      const started = await this.api.post(OperationSchema, '/v1/imports', {
        schema: ImportSchema,
        value,
      });
      const done = await finished(this.api, started, () => this.gone);
      if (done?.result.case === 'error') {
        this.error.set(done.result.value.message);
      } else if (done?.result.case === 'response') {
        return anyUnpack(done.result.value, ImportSchema) ?? null;
      }
    } catch (error) {
      this.error.set(
        error instanceof ApiError
          ? (error.violation('sourceUri') ?? error.message)
          : errorMessage(error),
      );
    } finally {
      this.busy.set('');
    }
    return null;
  }
}
