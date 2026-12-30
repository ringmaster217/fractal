import { inject, Injectable, signal } from '@angular/core';
import { type ServerInfo, ServerInfoSchema } from '@gen/fractal/v1/server_pb';

import { ApiClient } from './api/client';

/** What the server says about itself, before and after sign-in. */
@Injectable({ providedIn: 'root' })
export class Server {
  private readonly api = inject(ApiClient);

  readonly info = signal<ServerInfo | null>(null);

  private loading?: Promise<ServerInfo>;

  /** Returns what is known, asking the server the first time or when told to. */
  load(again = false): Promise<ServerInfo> {
    if (again || !this.loading) {
      this.loading = this.api.get(ServerInfoSchema, '/v1/serverInfo', { auth: false }).then(
        (info) => {
          this.info.set(info);
          return info;
        },
        (error: unknown) => {
          this.loading = undefined;
          throw error;
        },
      );
    }
    return this.loading;
  }
}
