import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import {
  Component,
  computed,
  effect,
  inject,
  input,
  output,
  signal,
  untracked,
} from '@angular/core';
import { TranscodeJobSchema, TranscribeRequestSchema } from '@gen/fractal/v1/transcode_job_pb';
import {
  type Transcript,
  type TranscriptContent,
  TranscriptContentSchema,
  Transcript_State as State,
  TranscriptSchema,
} from '@gen/fractal/v1/transcript_pb';
import { Permission } from '@gen/fractal/v1/user_pb';

import { ApiClient } from '../../../core/api/client';
import { errorMessage } from '../../../core/api/errors';
import { Auth } from '../../../core/auth/auth';
import { DialogFrame, Dialogs } from '../../../shared/dialog';
import { formatTimecode, languageName, seconds } from '../../../shared/format';
import { StateTag } from '../../../shared/state-tag';
import { Toasts } from '../../../shared/toasts';
import { follow, Loaded } from '../resource';
import { type ItemRef } from './target';

@Component({
  selector: 'app-transcript-dialog',
  imports: [DialogFrame],
  template: `
    <app-dialog-frame title="Transcript">
      @if (content(); as transcript) {
        <label class="field mb-3">
          <span class="sr-only">Find in the transcript</span>
          <input
            class="input"
            name="find"
            type="search"
            placeholder="Find in the transcript"
            (input)="find.set($any($event.target).value)"
          />
        </label>
        <ol class="flex flex-col gap-1.5 text-xs">
          @for (line of lines(); track $index) {
            <li class="flex gap-3">
              <span class="w-14 shrink-0 font-mono text-muted">{{ line.at }}</span>
              <span>{{ line.text }}</span>
            </li>
          } @empty {
            <li class="text-muted">Nothing found.</li>
          }
        </ol>
      } @else if (error()) {
        <p class="field-error" role="alert">{{ error() }}</p>
      } @else {
        <p class="text-muted" role="status">Loading…</p>
      }
      <ng-container actions>
        <button type="button" class="btn" (click)="ref.close()">Close</button>
      </ng-container>
    </app-dialog-frame>
  `,
})
export class TranscriptDialog {
  private readonly data = inject<{ item: ItemRef }>(DIALOG_DATA);
  protected readonly ref = inject(DialogRef);

  protected readonly content = signal<TranscriptContent | null>(null);
  protected readonly error = signal('');
  protected readonly find = signal('');

  protected readonly lines = computed(() => {
    const wanted = this.find().trim().toLocaleLowerCase();
    return (this.content()?.segments ?? [])
      .filter((s) => s.text.toLocaleLowerCase().includes(wanted))
      .map((s) => ({ at: formatTimecode(seconds(s.startTime)), text: s.text.trim() }));
  });

  constructor() {
    void inject(ApiClient)
      .get(TranscriptContentSchema, `${this.data.item.path}/transcript/content`, {
        query: { format: 'JSON' },
      })
      .then(
        (content) => this.content.set(content),
        (error: unknown) => this.error.set(errorMessage(error)),
      );
  }
}

@Component({
  selector: 'app-transcribe-dialog',
  imports: [DialogFrame],
  template: `
    <app-dialog-frame title="Transcribe">
      <form id="transcribe-form" class="flex flex-col gap-4" (submit)="save($event)">
        @if (error()) {
          <p class="field-error" role="alert">{{ error() }}</p>
        }
        <label class="field w-48">
          <span class="field-label">Spoken language</span>
          <input class="input" name="language" placeholder="Detect" />
          <span class="field-hint">A code such as en. Leave empty to have it detected.</span>
        </label>
      </form>
      <ng-container actions>
        <button type="button" class="btn" (click)="ref.close()">Cancel</button>
        <button type="submit" form="transcribe-form" class="btn btn-primary" [disabled]="busy()">
          Queue
        </button>
      </ng-container>
    </app-dialog-frame>
  `,
})
export class TranscribeDialog {
  private readonly data = inject<{ item: ItemRef }>(DIALOG_DATA);
  private readonly api = inject(ApiClient);
  protected readonly ref = inject<DialogRef<boolean>>(DialogRef);
  protected readonly busy = signal(false);
  protected readonly error = signal('');

  protected async save(event: Event): Promise<void> {
    event.preventDefault();
    const form = new FormData(event.target as HTMLFormElement);
    const language = ((form.get('language') as string | null) ?? '').trim();
    this.busy.set(true);
    this.error.set('');
    try {
      await this.api.post(TranscodeJobSchema, `${this.data.item.jobPath}:transcribe`, {
        schema: TranscribeRequestSchema,
        value: language ? { transcriptionOverride: { languageCode: language } } : {},
      });
      this.ref.close(true);
    } catch (error) {
      this.error.set(errorMessage(error));
    } finally {
      this.busy.set(false);
    }
  }
}

const FORMATS = [
  { format: 'VTT', label: 'WebVTT', extension: 'vtt' },
  { format: 'SRT', label: 'SRT', extension: 'srt' },
  { format: 'TEXT', label: 'Text', extension: 'txt' },
];

/** Where an item's transcript stands, and what it says. */
@Component({
  selector: 'app-transcript-panel',
  imports: [StateTag],
  template: `
    <section aria-labelledby="transcript-heading" class="flex flex-col gap-3">
      <h2 id="transcript-heading" class="group-label">Transcript</h2>
      @if (data.value(); as transcript) {
        <div class="card flex flex-wrap items-center gap-2 p-3 text-xs" data-testid="transcript">
          <div class="mr-auto">
            @switch (transcript.state) {
              @case (states.SUCCEEDED) {
                <p>{{ facts(transcript) }}</p>
              }
              @case (states.ABSENT) {
                <p class="text-muted">Not transcribed.</p>
              }
              @case (states.FAILED) {
                <p class="flex items-center gap-2">
                  <app-state-tag state="FAILED" />
                  {{ transcript.error?.message }}
                </p>
              }
              @default {
                <p class="flex items-center gap-2" role="status">
                  <app-state-tag
                    [state]="transcript.state === states.RUNNING ? 'RUNNING' : 'QUEUED'"
                  />
                  A transcript is being made.
                </p>
              }
            }
          </div>
          @if (transcript.state === states.SUCCEEDED) {
            <button type="button" class="btn" (click)="view()">Read</button>
            @for (option of formats; track option.format) {
              <button type="button" class="btn btn-ghost" (click)="download(option)">
                Download {{ option.label }}
              </button>
            }
          }
          @if (queue()) {
            <button type="button" class="btn" (click)="transcribe()">
              {{ transcript.state === states.SUCCEEDED ? 'Transcribe again' : 'Transcribe' }}
            </button>
          }
          @if (remove() && transcript.state === states.SUCCEEDED) {
            <button type="button" class="btn btn-ghost" (click)="delete()">Delete</button>
          }
        </div>
      } @else if (data.error()) {
        <p class="field-error" role="alert">{{ data.error() }}</p>
      } @else {
        <p class="text-muted" role="status">Loading…</p>
      }
    </section>
  `,
})
export class TranscriptPanel {
  private readonly api = inject(ApiClient);
  private readonly auth = inject(Auth);
  private readonly dialogs = inject(Dialogs);
  private readonly toasts = inject(Toasts);

  readonly item = input.required<ItemRef>();
  /** Changes when the item does: the transcript is then read again. */
  readonly version = input<unknown>();
  readonly transcribed = output<boolean>();

  protected readonly states = State;
  protected readonly formats = FORMATS;
  protected readonly data = new Loaded<Transcript>();
  protected readonly queue = computed(() => this.auth.can(Permission.TRANSCODE_MANAGE));
  protected readonly remove = computed(() => this.auth.can(Permission.MEDIA_DELETE));

  /** The item itself may be a new object each time the page is read. */
  private readonly id = computed(() => this.item().id);

  constructor() {
    effect(() => {
      this.id();
      untracked(() => this.data.clear());
    });
    effect(() => {
      this.id();
      this.version();
      untracked(() => void this.load());
    });
    effect(() => {
      const state = this.data.value()?.state;
      untracked(() => this.transcribed.emit(state === State.SUCCEEDED));
    });
    // Queuing and running are told of by the jobs, to those who may see them.
    follow(
      () => (this.queue() ? ['transcodeJobs'] : []),
      () => void this.load(),
    );
  }

  private load(): Promise<void> {
    const { path } = this.item();
    return this.data.load(() => this.api.get(TranscriptSchema, `${path}/transcript`));
  }

  protected facts(transcript: Transcript): string {
    return [
      languageName(transcript.languageCode),
      `${transcript.wordCount} words`,
      transcript.model ? `model ${transcript.model}` : '',
    ]
      .filter(Boolean)
      .join(' · ');
  }

  protected view(): void {
    this.dialogs.open(TranscriptDialog, { item: this.item() }, '40rem');
  }

  protected transcribe(): void {
    this.dialogs
      .open<boolean, { item: ItemRef }>(TranscribeDialog, { item: this.item() })
      .closed.subscribe((queued) => {
        if (queued) {
          this.toasts.show('Queued for transcription.', 'success');
          void this.load();
        }
      });
  }

  protected async download(option: (typeof FORMATS)[number]): Promise<void> {
    try {
      const response = await this.api.raw(`${this.item().path}/transcript/content`, {
        query: { format: option.format },
      });
      const link = document.createElement('a');
      link.href = URL.createObjectURL(await response.blob());
      link.download = `transcript-${this.item().id}.${option.extension}`;
      link.click();
      URL.revokeObjectURL(link.href);
    } catch (error) {
      this.toasts.show(errorMessage(error), 'error');
    }
  }

  protected async delete(): Promise<void> {
    const sure = await this.dialogs.confirm({
      title: 'Delete transcript',
      message: 'Delete the transcript? Subtitle tracks made from it are kept.',
      confirm: 'Delete',
      danger: true,
    });
    if (!sure) {
      return;
    }
    try {
      await this.api.delete(`${this.item().path}/transcript`);
    } catch (error) {
      this.toasts.show(errorMessage(error), 'error');
    }
    await this.load();
  }
}
