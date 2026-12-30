import { Component, computed, effect, inject, input, signal, untracked } from '@angular/core';
import { Title } from '@angular/platform-browser';
import { RouterLink } from '@angular/router';
import {
  ListPersonCreditsResponseSchema,
  type PersonCredit,
  PersonCredit_CreditType,
} from '@gen/fractal/v1/credits_pb';
import { type Person, PersonSchema } from '@gen/fractal/v1/person_pb';

import { ApiClient, url } from '../../core/api/client';
import { errorMessage } from '../../core/api/errors';
import { PosterCard } from '../../shared/cards';
import { Dialogs } from '../../shared/dialog';
import { AppImage } from '../../shared/image';
import { moviePoster, type Poster, showPoster } from '../library/models';
import { EditDialog, type EditRequest } from './edit-dialog';
import { episodeNumber } from './episode';
import { dateValue, field, parseDate, update } from './fields';
import { TitlePermissions } from './item-page';
import { Loaded } from './resource';

interface Role {
  poster: Poster;
  /** What they did in it, such as "as Ripley" or "Director". */
  roles: string;
}

@Component({
  selector: 'app-person-page',
  imports: [AppImage, PosterCard, RouterLink],
  templateUrl: './person.html',
})
export class PersonPage {
  private readonly api = inject(ApiClient);
  private readonly title = inject(Title);
  private readonly dialogs = inject(Dialogs);
  protected readonly may = new TitlePermissions();

  /** The ID in the route. */
  readonly person = input.required<string>();

  protected readonly data = new Loaded<Person>();
  private readonly credits = signal<PersonCredit[]>([]);
  private readonly nextPage = signal('');
  protected readonly creditsError = signal('');
  protected readonly hasMore = computed(() => this.nextPage() !== '');

  protected readonly born = computed(() => {
    const person = this.data.value();
    return [
      person?.knownForDepartment,
      dateValue(person?.birthDate) ? `Born ${dateValue(person?.birthDate)}` : '',
      dateValue(person?.deathDate) ? `Died ${dateValue(person?.deathDate)}` : '',
      person?.birthPlace,
    ].filter(Boolean);
  });

  /** One card per film or show, with everything they did in it. */
  protected readonly titles = computed(() => {
    const roles = new Map<string, { poster: Poster; roles: string[] }>();
    for (const credit of this.credits()) {
      const poster =
        credit.item.case === 'movie'
          ? moviePoster(credit.item.value)
          : credit.item.case === 'tvShow'
            ? showPoster(credit.item.value)
            : undefined;
      if (!poster) {
        continue;
      }
      const entry = roles.get(poster.id) ?? { poster: { ...poster, badges: [] }, roles: [] };
      entry.roles.push(role(credit));
      roles.set(poster.id, entry);
    }
    return [...roles.values()].map<Role>((r) => ({
      poster: r.poster,
      roles: [...new Set(r.roles.filter(Boolean))].join(', '),
    }));
  });

  protected readonly episodes = computed(() =>
    this.credits().flatMap((credit) =>
      credit.item.case === 'episode'
        ? [{ id: credit.creditId, episode: credit.item.value, role: role(credit) }]
        : [],
    ),
  );

  protected readonly number = episodeNumber;

  constructor() {
    effect(() => {
      this.person();
      untracked(() => {
        this.data.clear();
        this.credits.set([]);
        this.nextPage.set('');
        void this.load();
        void this.loadCredits();
      });
    });
  }

  private async load(): Promise<void> {
    const id = this.person();
    await this.data.load(() => this.api.get(PersonSchema, url`/v1/people/${id}`));
    const person = this.data.value();
    if (person) {
      this.title.setTitle(`${person.name} · Fractal`);
    }
  }

  protected async loadCredits(): Promise<void> {
    const id = this.person();
    this.creditsError.set('');
    try {
      const response = await this.api.get(
        ListPersonCreditsResponseSchema,
        url`/v1/people/${id}/credits`,
        { query: { pageSize: 100, pageToken: this.nextPage() } },
      );
      if (id === this.person()) {
        this.credits.update((list) => [...list, ...response.credits]);
        this.nextPage.set(response.nextPageToken);
      }
    } catch (error) {
      this.creditsError.set(errorMessage(error));
    }
  }

  protected edit(person: Person): void {
    const request: EditRequest = {
      title: 'Edit person',
      fields: [
        field('name', 'Name', person.name),
        field('sortName', 'Sort name', person.sortName),
        field('biography', 'Biography', person.biography, 'textarea'),
        field('birthDate', 'Born', dateValue(person.birthDate), 'date'),
        field('deathDate', 'Died', dateValue(person.deathDate), 'date'),
        field('birthPlace', 'Birthplace', person.birthPlace),
        field('knownForDepartment', 'Known for', person.knownForDepartment),
      ],
      save: async (changed) => {
        const { value, mask } = update(changed, undefined, {
          birthDate: parseDate,
          deathDate: parseDate,
        });
        await this.api.patch(PersonSchema, url`/v1/people/${person.id}`, value, mask);
        await this.load();
      },
    };
    this.dialogs.open(EditDialog, request, '36rem');
  }
}

function role(credit: PersonCredit): string {
  if (credit.creditType === PersonCredit_CreditType.CAST) {
    return credit.character ? `as ${credit.character}` : 'Cast';
  }
  return credit.job;
}
