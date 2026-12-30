import { Component, inject, input } from '@angular/core';
import {
  type TranscodeTask,
  TranscodeTask_State as State,
} from '@gen/fractal/v1/transcode_task_pb';

import { Dialogs } from '../../shared/dialog';
import { Progress } from '../../shared/progress';
import { StateTag } from '../../shared/state-tag';
import { JobActions, taskName, taskNote, taskPace, WorkerNames } from './job-data';
import { LogDialog, type LogRequest } from './log-dialog';

/** The tasks of a job. */
@Component({
  selector: 'app-task-table',
  imports: [Progress, StateTag],
  template: `
    <table class="table">
      <thead>
        <tr>
          <th scope="col">Task</th>
          <th scope="col">State</th>
          <th scope="col">Progress</th>
          <th scope="col">Worker</th>
          <th scope="col">Attempts</th>
          <th scope="col"><span class="sr-only">Actions</span></th>
        </tr>
      </thead>
      <tbody>
        @for (task of tasks(); track task.id) {
          <tr>
            <td>
              {{ name(task) }}
              @if (note(task); as n) {
                <p
                  class="max-w-md text-[11px]"
                  [class]="n.error ? 'text-danger' : 'text-muted'"
                  data-testid="task-note"
                >
                  {{ n.text }}
                </p>
              }
            </td>
            <td><app-state-tag [state]="state(task)" /></td>
            <td class="min-w-40">
              @if (task.state === State.RUNNING || task.state === State.LEASED) {
                <div class="flex items-center gap-2">
                  <app-progress
                    class="w-24"
                    [value]="task.progress?.percent ?? 0"
                    [label]="'Progress of ' + name(task)"
                  />
                  <span class="text-[11px] tabular-nums">{{ task.progress?.percent ?? 0 }}%</span>
                </div>
                <p class="text-[11px] text-muted">{{ pace(task) }}</p>
              } @else if (task.state === State.SUCCEEDED) {
                <span class="text-[11px] text-muted">Done</span>
              }
            </td>
            <td class="text-[11px]">
              {{ task.assignedWorkerId ? workers().of(task.assignedWorkerId) : '' }}
            </td>
            <td class="tabular-nums">{{ task.attemptCount }} / {{ task.maxAttempts }}</td>
            <td class="text-right whitespace-nowrap">
              @if (task.logPath) {
                <button type="button" class="btn btn-ghost" (click)="log(task)">Log</button>
              }
              @if (cancellable(task)) {
                <button type="button" class="btn btn-ghost" (click)="actions().cancelTask(task)">
                  Cancel
                </button>
              }
              @if (task.state === State.FAILED || task.state === State.CANCELLED) {
                <button type="button" class="btn btn-ghost" (click)="actions().retryTask(task)">
                  Retry
                </button>
              }
            </td>
          </tr>
        }
      </tbody>
    </table>
  `,
})
export class TaskTable {
  private readonly dialogs = inject(Dialogs);

  readonly tasks = input.required<TranscodeTask[]>();
  readonly actions = input.required<JobActions>();
  readonly workers = input.required<WorkerNames>();

  protected readonly State = State;
  protected readonly name = taskName;
  protected readonly note = taskNote;
  protected readonly pace = taskPace;

  protected state(task: TranscodeTask): string {
    return State[task.state];
  }

  protected cancellable(task: TranscodeTask): boolean {
    return [State.QUEUED, State.LEASED, State.RUNNING].includes(task.state);
  }

  protected log(task: TranscodeTask): void {
    this.dialogs.open<void, LogRequest>(
      LogDialog,
      { title: `Log: ${taskName(task)}`, path: task.logPath },
      '52rem',
    );
  }
}
