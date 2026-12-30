import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { Component, inject, signal } from '@angular/core';

import { ApiError, errorMessage } from '../../core/api/errors';
import { DialogFrame } from '../../shared/dialog';

export interface EditField {
  /** The field's name in the API, as the update mask names it. */
  key: string;
  label: string;
  type: 'text' | 'textarea' | 'date' | 'list' | 'number';
  value: string;
}

export interface EditRequest {
  title: string;
  fields: EditField[];
  /** Whether a lookup is kept from writing over it; absent where it cannot be. */
  locked?: boolean;
  /** Sends the fields that were changed. */
  save: (changed: Record<string, string>, locked: boolean | undefined) => Promise<unknown>;
}

export const CONFLICT =
  'Someone else changed this while you were editing, so your changes were not saved. ' +
  'Close this and edit again to start from the latest version.';

/** Edits a title's metadata. */
@Component({
  selector: 'app-edit-dialog',
  imports: [DialogFrame],
  template: `
    <app-dialog-frame [title]="data.title">
      <form id="edit-form" class="flex flex-col gap-3" (submit)="save($event)" novalidate>
        @if (error()) {
          <p class="field-error" role="alert">{{ error() }}</p>
        }
        @for (field of data.fields; track field.key) {
          <div class="field">
            <label class="field-label" [for]="'edit-' + field.key">{{ field.label }}</label>
            @if (field.type === 'textarea') {
              <textarea
                class="input min-h-24"
                [id]="'edit-' + field.key"
                [name]="field.key"
                [value]="field.value"
                [attr.aria-invalid]="!!violation(field.key)"
                (input)="set(field.key, $any($event.target).value)"
              ></textarea>
            } @else {
              <input
                class="input"
                [id]="'edit-' + field.key"
                [type]="field.type === 'date' ? 'date' : 'text'"
                [attr.inputmode]="field.type === 'number' ? 'numeric' : null"
                [name]="field.key"
                [value]="field.value"
                [attr.aria-invalid]="!!violation(field.key)"
                (input)="set(field.key, $any($event.target).value)"
              />
            }
            @if (field.type === 'list') {
              <span class="field-hint">Separate with commas.</span>
            }
            @if (violation(field.key); as problem) {
              <span class="field-error">{{ problem }}</span>
            }
          </div>
        }
        @if (data.locked !== undefined) {
          <label class="flex items-start gap-2 text-xs">
            <input
              type="checkbox"
              name="metadataLocked"
              class="mt-0.5"
              [checked]="locked"
              (change)="locked = $any($event.target).checked"
            />
            <span>
              Lock metadata
              <span class="block text-muted">A metadata lookup will not write over it.</span>
            </span>
          </label>
        }
      </form>
      <ng-container actions>
        <button type="button" class="btn" (click)="ref.close()">Cancel</button>
        <button type="submit" form="edit-form" class="btn btn-primary" [disabled]="saving()">
          Save
        </button>
      </ng-container>
    </app-dialog-frame>
  `,
})
export class EditDialog {
  protected readonly data = inject<EditRequest>(DIALOG_DATA);
  protected readonly ref = inject<DialogRef<boolean>>(DialogRef);

  private readonly values = Object.fromEntries(this.data.fields.map((f) => [f.key, f.value]));
  protected locked = this.data.locked;

  protected readonly saving = signal(false);
  protected readonly error = signal('');
  private readonly failure = signal<ApiError | null>(null);

  protected set(key: string, value: string): void {
    this.values[key] = value;
  }

  protected violation(key: string): string | undefined {
    return this.failure()?.violation(key);
  }

  protected async save(event: Event): Promise<void> {
    event.preventDefault();
    const changed = Object.fromEntries(
      this.data.fields
        .filter((f) => this.values[f.key] !== f.value)
        .map((f) => [f.key, this.values[f.key]]),
    );
    if (!Object.keys(changed).length && this.locked === this.data.locked) {
      this.ref.close(false);
      return;
    }
    this.saving.set(true);
    this.error.set('');
    this.failure.set(null);
    try {
      await this.data.save(changed, this.locked === this.data.locked ? undefined : this.locked);
      this.ref.close(true);
    } catch (error) {
      if (error instanceof ApiError && error.status === 'ABORTED') {
        this.error.set(CONFLICT);
      } else {
        this.failure.set(error instanceof ApiError ? error : null);
        // What is said under a field is not said twice.
        const marked = this.data.fields.some((f) => this.violation(f.key));
        this.error.set(marked ? 'Check the fields marked below.' : errorMessage(error));
      }
    } finally {
      this.saving.set(false);
    }
  }
}
