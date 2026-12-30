// A stand-in for The Movie Database: two films and one show.

import { readFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { type AddressInfo } from 'node:net';
import { basename, join } from 'node:path';

import { picture } from './media.ts';

export const TMDB_KEY = '0123456789abcdef0123456789abcdef';

const PICTURES = {
  'alien.png': ['darkgreen', 200, 300],
  'arrival.png': ['navy', 200, 300],
  'severance.png': ['teal', 200, 300],
  'backdrop.png': ['gray', 640, 360],
  'face.png': ['orange', 200, 300],
  'still.png': ['purple', 320, 180],
} as const;

const films = [
  {
    id: 348,
    title: 'Alien',
    original_title: 'Alien',
    release_date: '1979-05-25',
    tagline: 'In space no one can hear you scream.',
    overview: 'The crew of the Nostromo answer a signal and bring something back.',
    runtime: 117,
    poster_path: '/alien.png',
    genres: [{ id: 27, name: 'Horror' }],
  },
  {
    id: 329865,
    title: 'Arrival',
    original_title: 'Arrival',
    release_date: '2016-11-11',
    tagline: 'Why are they here?',
    overview: 'A linguist is asked to speak with visitors.',
    runtime: 116,
    poster_path: '/arrival.png',
    genres: [{ id: 878, name: 'Science Fiction' }],
  },
];

const show = {
  id: 95396,
  name: 'Severance',
  original_name: 'Severance',
  first_air_date: '2022-02-18',
  status: 'Returning Series',
  overview: 'Office workers whose memories are divided between work and home.',
  poster_path: '/severance.png',
  backdrop_path: '/backdrop.png',
  genres: [{ id: 18, name: 'Drama' }],
};

const cast = [
  { id: 10205, name: 'Sigourney Weaver', character: 'Ripley', order: 0, profile_path: '/face.png' },
];

function answer(path: string, search: URLSearchParams): unknown {
  const wanted = (search.get('query') ?? '').toLowerCase();
  if (path === '/search/movie') {
    return { results: films.filter((f) => f.title.toLowerCase() === wanted) };
  }
  if (path === '/search/tv') {
    return { results: show.name.toLowerCase() === wanted ? [show] : [] };
  }
  const film = films.find((f) => path === `/movie/${f.id}`);
  if (film) {
    return {
      ...film,
      backdrop_path: '/backdrop.png',
      credits: {
        cast,
        crew: [{ id: 578, name: 'Ridley Scott', job: 'Director', department: 'Directing' }],
      },
    };
  }
  if (path === `/tv/${show.id}`) {
    return { ...show, aggregate_credits: { cast: [], crew: [] } };
  }
  if (path === `/tv/${show.id}/season/1`) {
    return {
      id: 1,
      name: 'Season 1',
      poster_path: '/severance.png',
      air_date: '2022-02-18',
      episodes: ['Good News About Hell', 'Half Loop'].map((name, i) => ({
        id: 100 + i,
        episode_number: i + 1,
        name,
        overview: `Episode ${i + 1}.`,
        air_date: '2022-02-18',
        still_path: '/still.png',
      })),
    };
  }
  if (path.startsWith('/person/')) {
    return { biography: 'An actor.', known_for_department: 'Acting', profile_path: '/face.png' };
  }
  return undefined;
}

/** Serves it, with its pictures made in `dir`. */
export async function startTMDB(dir: string): Promise<{ url: string; close: () => void }> {
  for (const [name, [colour, width, height]] of Object.entries(PICTURES)) {
    picture(join(dir, name), colour, width, height);
  }
  const server = createServer((req, res) => {
    const { pathname, searchParams } = new URL(req.url ?? '/', 'http://localhost');
    if (pathname.startsWith('/img/')) {
      const name = basename(pathname);
      if (name in PICTURES) {
        res.writeHead(200, { 'Content-Type': 'image/png' }).end(readFileSync(join(dir, name)));
        return;
      }
    } else if (pathname.startsWith('/3/')) {
      if (searchParams.get('api_key') !== TMDB_KEY) {
        res.writeHead(401).end('{"status_message":"Invalid API key."}');
        return;
      }
      const body = answer(pathname.slice(2), searchParams);
      if (body) {
        res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify(body));
        return;
      }
    }
    res.writeHead(404).end('{"status_message":"Not found."}');
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  const { port } = server.address() as AddressInfo;
  return {
    url: `http://127.0.0.1:${port}`,
    close: () => {
      server.close();
      server.closeAllConnections();
    },
  };
}
