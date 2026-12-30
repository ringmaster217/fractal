// Load test: a catalog of many films, then many streams at once while others
// browse. It prints what it measured, as Markdown.
//
//   make build && npm run load          (from e2e/)
//
// LOAD_ITEMS, LOAD_STREAMS, LOAD_SECONDS and LOAD_DIR change its size and
// where it works. It reads the server's memory and CPU time from /proc, so it
// needs Linux.

import { copyFileSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { cpus, totalmem } from 'node:os';
import { join, resolve } from 'node:path';
import { setTimeout as sleep } from 'node:timers/promises';

import { clip } from '../support/media.ts';
import { startServer } from '../support/server.ts';

const ITEMS = Number(process.env.LOAD_ITEMS ?? 20_000);
const STREAMS = Number(process.env.LOAD_STREAMS ?? 100);
const SECONDS = Number(process.env.LOAD_SECONDS ?? 60);
const WORK = resolve(process.env.LOAD_DIR ?? join(import.meta.dirname, '../.work/load'));
const FLAT_OUT_SECONDS = 15;
const VIEWERS = 20;
const PASSWORD = 'correct horse battery';

const report: string[] = [];
const say = (line = '') => {
  report.push(line);
  console.log(line);
};

let url = '';
let failures = 0;

async function request(method: string, path: string, token = '', body?: unknown) {
  const res = await fetch(new URL(path, url), {
    method,
    headers: {
      ...(token ? { Authorization: `Bearer ${token}` } : {}),
      ...(body === undefined ? {} : { 'Content-Type': 'application/json' }),
    },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (!res.ok) throw new Error(`${method} ${path}: ${res.status} ${await res.text()}`);
  return res;
}
async function api<T = any>(method: string, path: string, token = '', body?: unknown): Promise<T> {
  return (await (await request(method, path, token, body)).json()) as T;
}

/** The time one request takes, its body read, in milliseconds. */
async function timed(path: string, token = '', range?: string) {
  const started = performance.now();
  const headers: Record<string, string> = {};
  if (token) headers.Authorization = `Bearer ${token}`;
  if (range) headers.Range = `bytes=${range}`;
  const res = await fetch(new URL(path, url), { headers });
  const bytes = (await res.arrayBuffer()).byteLength;
  if (!res.ok) {
    failures++;
    console.error(`GET ${path.split('?')[0]}: ${res.status}`);
  }
  return { ms: performance.now() - started, bytes };
}

function percentile(values: number[], p: number): string {
  const sorted = [...values].sort((a, b) => a - b);
  const at = sorted[Math.min(sorted.length - 1, Math.floor((p / 100) * sorted.length))] ?? 0;
  return `${at.toFixed(at < 10 ? 1 : 0)} ms`;
}

function memory(pid: number): number {
  const line = /VmRSS:\s+(\d+) kB/.exec(readFileSync(`/proc/${pid}/status`, 'utf8'));
  return Number(line?.[1] ?? 0) / 1024;
}

/** CPU seconds the process has used, at the usual 100 ticks a second. */
function cpu(pid: number): number {
  const fields = readFileSync(`/proc/${pid}/stat`, 'utf8').split(') ')[1].split(' ');
  return (Number(fields[11]) + Number(fields[12])) / 100;
}

interface Segment {
  path: string;
  range?: string;
}

/** What a player fetches of one representation: its start, and its segments. */
interface Track {
  init: Segment;
  segments: Segment[];
}

/** The first video and the first audio representation of a manifest. */
function tracks(manifest: string, base: string): Track[] {
  const attribute = (tag: string, name: string) =>
    new RegExp(`\\s${name}="([^"]*)"`).exec(tag)?.[1].replaceAll('&amp;', '&') ?? '';
  const at = (relative: string) => new URL(relative, base).toString();
  const found: Track[] = [];
  for (const type of ['video', 'audio']) {
    const set = [...manifest.matchAll(/<AdaptationSet[^>]*>[\s\S]*?<\/AdaptationSet>/g)]
      .map((m) => m[0])
      .find((s) => s.includes(`contentType="${type}"`) || s.includes(`mimeType="${type}/`));
    const one = set && /<Representation[\s\S]*?<\/Representation>/.exec(set)?.[0];
    if (!one) throw new Error(`no ${type} in the manifest:\n${manifest}`);
    const template = /<SegmentTemplate[^>]*>/.exec(one)?.[0];
    if (template) {
      let count = 0;
      for (const [s] of one.matchAll(/<S [^>]*>/g)) count += 1 + Number(attribute(s, 'r') || 0);
      const media = attribute(template, 'media');
      found.push({
        init: { path: at(attribute(template, 'initialization')) },
        segments: Array.from({ length: count }, (_, i) => ({
          path: at(media.replace('$Number%05d$', String(i + 1).padStart(5, '0'))),
        })),
      });
    } else {
      const init = /<Initialization [^>]*>/.exec(one)![0];
      found.push({
        init: { path: at(attribute(init, 'sourceURL')), range: attribute(init, 'range') },
        segments: [...one.matchAll(/<SegmentURL [^>]*>/g)].map(([s]) => ({
          path: at(attribute(s, 'media')),
          range: attribute(s, 'mediaRange'),
        })),
      });
    }
  }
  return found;
}

// --- The library ---

rmSync(WORK, { recursive: true, force: true });
const films = join(WORK, 'media/films');
const cache = join(WORK, 'cache');
mkdirSync(cache, { recursive: true });
mkdirSync(films, { recursive: true });
console.error(`making ${ITEMS} films…`);
const tiny = join(WORK, 'tiny.mkv');
clip(tiny, 1);
for (let i = 1; i < ITEMS; i++) {
  const title = `Film ${String(i).padStart(5, '0')} (${1950 + (i % 70)})`;
  copyFileSync(tiny, join(films, `${title}.mkv`));
}
clip(join(films, 'Stream Film (2000).mkv'), 120);

const server = await startServer(join(WORK, 'server'), {
  FRACTAL_BROWSE_ROOTS: `${join(WORK, 'media')}:${cache}`,
  FRACTAL_LOG_LEVEL: 'warn',
});
url = server.url;
let peak = 0;
const sampler = setInterval(() => (peak = Math.max(peak, memory(server.pid))), 500);

try {
  const { accessToken: owner } = await api('POST', '/v1/auth:setup', '', {
    username: 'owner',
    password: PASSWORD,
  });
  await api('POST', '/v1/storageLocations?id=cache', owner, { path: cache, enabled: true });
  await api('POST', '/v1/libraries?id=films', owner, {
    displayName: 'Films',
    contentType: 'MOVIES',
    directories: [films],
    enabled: true,
  });

  const scan = async () => {
    const started = Date.now();
    const operation = await api('POST', '/v1/libraries/films:scan', owner);
    let state = operation;
    while (!state.done) {
      await sleep(500);
      state = await api('GET', `/v1/operations/${operation.name ?? operation.id}`, owner);
    }
    if (state.error) throw new Error(`scan: ${JSON.stringify(state.error)}`);
    return (Date.now() - started) / 1000;
  };

  say(`## ${ITEMS.toLocaleString('en-US')} films, ${STREAMS} streams`);
  say();
  const processors = cpus();
  say(
    `Machine: ${processors.length} × ${processors[0].model}, ` +
      `${(totalmem() / 2 ** 30).toFixed(0)} GiB of memory. ` +
      `Server and load generator share it.`,
  );
  say();
  console.error('scanning…');
  const firstScan = await scan();
  say(
    `- First scan: ${firstScan.toFixed(0)} s (${(ITEMS / firstScan).toFixed(0)} files a second).`,
  );
  say(`- Scan again with nothing changed: ${(await scan()).toFixed(1)} s.`);
  const list = await api('GET', '/v1/movies?pageSize=1&filter=title%3D%22Stream%20Film%22', owner);
  const streamed: string = list.movies[0].id;
  const all = await api('GET', '/v1/movies?pageSize=1', owner);
  if (all.totalSize !== ITEMS) throw new Error(`${all.totalSize} films, not ${ITEMS}`);
  say(`- Memory after scanning: ${memory(server.pid).toFixed(0)} MiB resident.`);

  // --- Browsing ---

  const deep = await api('GET', '/v1/movies?pageSize=500&orderBy=sortTitle', owner);
  const reads: [string, string][] = [
    ['First page of films', '/v1/movies?pageSize=60&orderBy=sortTitle'],
    ['A later page', `/v1/movies?pageSize=60&orderBy=sortTitle&pageToken=${deep.nextPageToken}`],
    ['Recently added', '/v1/movies?pageSize=20&orderBy=createTime%20desc'],
    ['Unwatched, counted', '/v1/movies?pageSize=1&filter=userState.played%20%3D%20false'],
    ['One film', `/v1/movies/${streamed}`],
    ['Search', '/v1:search?query=film%20012'],
    ['Search, misspelt', '/v1:search?query=straem%20film'],
    ['Suggestions', '/v1:searchSuggest?query=fil'],
    ['Continue watching', '/v1/users/me/continueWatching'],
  ];
  say();
  say('| Request, one at a time | median | 95th |');
  say('| --- | --- | --- |');
  for (const [name, path] of reads) {
    const times: number[] = [];
    for (let i = 0; i < 40; i++) times.push((await timed(path, owner)).ms);
    say(`| ${name} | ${percentile(times, 50)} | ${percentile(times, 95)} |`);
  }

  // --- Streams ---

  console.error('transcoding the film to stream…');
  const job = await api('POST', `/v1/movies/${streamed}:transcode`, owner, {});
  for (;;) {
    const { state } = await api('GET', `/v1/transcodeJobs/${job.id}`, owner);
    if (state === 'SUCCEEDED') break;
    if (state === 'FAILED' || state === 'CANCELLED') throw new Error(`the job ${state}`);
    await sleep(500);
  }

  const viewers: string[] = [];
  for (let i = 0; i < VIEWERS; i++) {
    const username = `viewer${i}`;
    await api('POST', '/v1/users', owner, { username, password: PASSWORD, role: 'MEMBER' });
    const signIn = await api('POST', '/v1/auth:signIn', '', { username, password: PASSWORD });
    viewers.push(signIn.accessToken);
  }

  const open = async (i: number) => {
    const token = viewers[i % VIEWERS];
    const session = await api('POST', `/v1/movies/${streamed}:createPlaybackSession`, token, {
      deviceName: `load ${i}`,
      deviceId: `load-${i}`,
    });
    const manifestUrl = new URL(session.manifestUrl, url).toString();
    const manifest = await (await request('GET', manifestUrl)).text();
    return { token, id: session.session.id, tracks: tracks(manifest, manifestUrl) };
  };

  /** Plays until `deadline`, a segment every `every` ms, or flat out with 0. */
  const play = async (
    i: number,
    deadline: number,
    every: number,
    latencies: number[],
    sent: { bytes: number },
  ) => {
    // Spread over a segment's length, as viewers would be.
    await sleep((every * i) / STREAMS);
    const stream = await open(i);
    for (const track of stream.tracks) {
      await timed(track.init.path, '', track.init.range);
    }
    const length = stream.tracks[0].segments.length;
    for (let n = 0; Date.now() < deadline; n++) {
      const due = Date.now() + every;
      for (const track of stream.tracks) {
        const segment = track.segments[n % track.segments.length];
        const got = await timed(segment.path, '', segment.range);
        latencies.push(got.ms);
        sent.bytes += got.bytes;
      }
      if (every && n % 2 === 0) {
        await request(
          'PATCH',
          `/v1/users/me/watchStates/${streamed}?updateMask=position&allowMissing=true`,
          stream.token,
          {
            position: `${(n % length) * 6 + 1}s`,
            playbackSessionId: stream.id,
          },
        );
      }
      await sleep(Math.max(0, Math.min(due, deadline) - Date.now()));
    }
  };

  const phase = async (name: string, count: number, seconds: number, every: number) => {
    console.error(`${name}…`);
    const latencies: number[] = [];
    const browsing: number[] = [];
    const sent = { bytes: 0 };
    const before = cpu(server.pid);
    peak = memory(server.pid);
    const failed = failures;
    const deadline = Date.now() + seconds * 1000;
    const browse = async () => {
      for (let n = 0; Date.now() < deadline; n++) {
        browsing.push((await timed(reads[n % reads.length][1], viewers[n % VIEWERS])).ms);
        await sleep(100);
      }
    };
    const started = Date.now();
    await Promise.all([
      browse(),
      ...Array.from({ length: count }, (_, i) => play(i, deadline, every, latencies, sent)),
    ]);
    const took = (Date.now() - started) / 1000;
    say();
    say(`### ${name}`);
    say();
    say(
      `- ${latencies.length} segment requests in ${took.toFixed(0)} s, ${failures - failed} failed.`,
    );
    say(`- Sent ${(sent.bytes / 2 ** 20 / took).toFixed(1)} MiB a second.`);
    say(
      `- Segment: median ${percentile(latencies, 50)}, 95th ${percentile(latencies, 95)}, ` +
        `99th ${percentile(latencies, 99)}.`,
    );
    say(
      `- Browsing meanwhile (${browsing.length} requests): median ${percentile(browsing, 50)}, ` +
        `95th ${percentile(browsing, 95)}, 99th ${percentile(browsing, 99)}.`,
    );
    say(
      `- Server: ${((cpu(server.pid) - before) / took).toFixed(2)} CPU cores on average, ` +
        `${peak.toFixed(0)} MiB resident at most.`,
    );
  };

  await phase(`${STREAMS} streams at playing speed`, STREAMS, SECONDS, 6000);
  await phase(`${VIEWERS} streams as fast as they can`, VIEWERS, FLAT_OUT_SECONDS, 0);

  writeFileSync(join(WORK, 'report.md'), report.join('\n') + '\n');
  if (failures) process.exitCode = 1;
} finally {
  clearInterval(sampler);
  await server.stop();
}
