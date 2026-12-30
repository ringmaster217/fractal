import { Component, computed, input } from '@angular/core';
import { RouterLink } from '@angular/router';
import { type CastMember, type CrewMember } from '@gen/fractal/v1/person_pb';

import { AppImage } from '../../shared/image';

/** Who is in it and who made it. */
@Component({
  selector: 'app-credits',
  imports: [AppImage, RouterLink],
  host: { class: 'block' },
  template: `
    @if (cast().length) {
      <section aria-labelledby="cast-heading">
        <h2 id="cast-heading" class="group-label mb-3">{{ castLabel() }}</h2>
        <ul class="flex gap-3 overflow-x-auto pb-1">
          @for (member of cast(); track member.creditId) {
            <li class="w-24 shrink-0">
              <a class="block rounded text-center" [routerLink]="['/people', member.personId]">
                <app-image
                  class="mx-auto size-20 rounded-full bg-card"
                  [image]="member.profileImage"
                  alt=""
                  [width]="80"
                />
                <p class="mt-1.5 truncate text-xs font-medium">{{ member.name }}</p>
                <p class="truncate text-[11px] text-muted">{{ member.character }}</p>
              </a>
            </li>
          }
        </ul>
      </section>
    }
    @if (jobs().length) {
      <section aria-labelledby="crew-heading" [class.mt-5]="cast().length">
        <h2 id="crew-heading" class="group-label mb-2">Crew</h2>
        <dl class="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1 text-xs">
          @for (job of jobs(); track job.job) {
            <dt class="text-muted">{{ job.job }}</dt>
            <dd class="flex flex-wrap gap-x-2">
              @for (member of job.members; track member.creditId) {
                <a class="hover:text-accent-fg" [routerLink]="['/people', member.personId]">{{
                  member.name
                }}</a>
              }
            </dd>
          }
        </dl>
      </section>
    }
  `,
})
export class Credits {
  readonly cast = input<CastMember[]>([]);
  readonly crew = input<CrewMember[]>([]);
  readonly castLabel = input('Cast');

  protected readonly jobs = computed(() => {
    const jobs = new Map<string, CrewMember[]>();
    for (const member of this.crew()) {
      const members = jobs.get(member.job) ?? [];
      jobs.set(member.job, [...members, member]);
    }
    return [...jobs].map(([job, members]) => ({ job, members }));
  });
}
