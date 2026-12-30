import { Component, inject, input, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { Router } from '@angular/router';

import { errorMessage } from '../core/api/errors';
import { Auth } from '../core/auth/auth';
import { Server } from '../core/server';
import { Logo } from '../shared/logo';

/** Where to go after signing in: only ever a page of this app. */
export function safeRedirect(redirect: string | undefined): string {
  return redirect?.startsWith('/') && !redirect.startsWith('//') ? redirect : '/';
}

@Component({
  selector: 'app-sign-in',
  imports: [FormsModule, Logo],
  host: { class: 'flex min-h-dvh items-center justify-center p-4' },
  template: `
    <main class="card w-full max-w-80 p-6">
      <div class="mb-5 flex flex-col items-center gap-2">
        <app-logo [size]="32" />
        <h1 class="text-base font-semibold">
          Sign in to {{ server.info()?.serverName || 'Fractal' }}
        </h1>
      </div>
      <form (ngSubmit)="submit()" class="flex flex-col gap-3">
        <label class="field">
          <span class="field-label">Username</span>
          <input
            class="input"
            name="username"
            autocomplete="username"
            autocapitalize="none"
            required
            [(ngModel)]="username"
          />
        </label>
        <label class="field">
          <span class="field-label">Password</span>
          <input
            class="input"
            name="password"
            type="password"
            autocomplete="current-password"
            required
            [(ngModel)]="password"
          />
        </label>
        @if (error()) {
          <p class="field-error" role="alert">{{ error() }}</p>
        }
        <button type="submit" class="btn btn-primary mt-1" [disabled]="busy()">
          {{ busy() ? 'Signing in…' : 'Sign in' }}
        </button>
      </form>
    </main>
  `,
})
export class SignIn {
  private readonly auth = inject(Auth);
  private readonly router = inject(Router);
  protected readonly server = inject(Server);

  /** The page that asked for a sign-in, from the query. */
  readonly redirect = input<string>();

  protected username = '';
  protected password = '';
  protected readonly busy = signal(false);
  protected readonly error = signal('');

  constructor() {
    this.server.load().catch((error: unknown) => this.error.set(errorMessage(error)));
  }

  protected async submit(): Promise<void> {
    if (!this.username || !this.password) {
      this.error.set('Enter your username and password.');
      return;
    }
    this.busy.set(true);
    this.error.set('');
    try {
      await this.auth.signIn(this.username, this.password);
      await this.router.navigateByUrl(safeRedirect(this.redirect()));
    } catch (error) {
      this.error.set(errorMessage(error));
    } finally {
      this.busy.set(false);
    }
  }
}
