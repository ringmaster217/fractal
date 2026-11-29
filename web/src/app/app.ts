import { Component, inject } from '@angular/core';
import { toSignal } from '@angular/core/rxjs-interop';
import { RouterOutlet } from '@angular/router';
import { catchError, of } from 'rxjs';

import { SystemServiceService, V1SystemInfo } from './api';

@Component({
  imports: [RouterOutlet],
  selector: 'app-root',
  styleUrl: './app.scss',
  templateUrl: './app.html',
})
export class App {
  private readonly system = inject(SystemServiceService);

  protected readonly info = toSignal<V1SystemInfo | null>(
    this.system.systemServiceGetSystemInfo().pipe(catchError(() => of(null))),
  );
}
