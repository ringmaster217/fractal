import React, { useState } from "react";

// ─── Tokens ───────────────────────────────────────────────────────────────────
const C = {
  rail: "#0B0E15",
  panel: "#111720",
  surface: "#161D2B",
  card: "#1C2538",
  cardHover: "#212D42",
  border: "rgba(255,255,255,0.07)",
  fg: "#E2E8F8",
  muted: "rgba(226,232,248,0.45)",
  faint: "rgba(226,232,248,0.10)",
  blue: "#6366F1",
  blueBg: "rgba(99,102,241,0.14)",
  success: "#34C97A",
  successBg: "rgba(52,201,122,0.12)",
  warn: "#E8A23A",
  warnBg: "rgba(232,162,58,0.12)",
  danger: "#E05252",
  dangerBg: "rgba(224,82,82,0.12)",
};

// ─── Icon primitives ──────────────────────────────────────────────────────────
function Svg({ d, size = 16, sw = 1.65 }: { d: string | string[]; size?: number; sw?: number }) {
  const paths = Array.isArray(d) ? d : [d];
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" fill="none"
      stroke="currentColor" strokeWidth={sw} strokeLinecap="round" strokeLinejoin="round">
      {paths.map((p, i) => <path key={i} d={p} />)}
    </svg>
  );
}
function SvgFill({ d, size = 16 }: { d: string; size?: number }) {
  return <svg width={size} height={size} viewBox="0 0 24 24" fill="currentColor"><path d={d} /></svg>;
}

const P = {
  home: ["M3 9.5L12 3l9 6.5V21a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V9.5z", "M9 22V12h6v10"],
  film: ["M2 2h20v20H2z", "M7 2v20M17 2v20M2 12h20M2 7h5M17 7h5M2 17h5M17 17h5"],
  tv: ["M2 4h20v15H2z", "M8 20h8M12 19v1"],
  search: ["M11 11m-8 0a8 8 0 1 0 16 0a8 8 0 1 0-16 0", "M21 21l-4.35-4.35"],
  cpu: ["M9 3H5a2 2 0 0 0-2 2v4m6-6h10a2 2 0 0 1 2 2v4M9 3v18m0 0h10a2 2 0 0 0 2-2V9M9 21H5a2 2 0 0 1-2-2V9m0 0h18"],
  settings: ["M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6z", "M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06A1.65 1.65 0 0 0 4.68 15a1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06A1.65 1.65 0 0 0 9 4.68a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06A1.65 1.65 0 0 0 19.4 9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"],
  users: ["M17 21v-2a4 4 0 0 0-4-4H5a4 4 0 0 0-4 4v2", "M9 11a4 4 0 1 0 0-8 4 4 0 0 0 0 8z", "M23 21v-2a4 4 0 0 0-3-3.87M16 3.13a4 4 0 0 1 0 7.75"],
  bell: ["M18 8A6 6 0 0 0 6 8c0 7-3 9-3 9h18s-3-2-3-9", "M13.73 21a2 2 0 0 1-3.46 0"],
  play: "M5 3l14 9-14 9V3z",
  plus: "M12 5v14M5 12h14",
  filter: "M22 3H2l8 9.46V19l4 2v-8.54L22 3z",
  moreV: "M12 5a1 1 0 1 0 0 2 1 1 0 0 0 0-2zm0 6a1 1 0 1 0 0 2 1 1 0 0 0 0-2zm0 6a1 1 0 1 0 0 2 1 1 0 0 0 0-2z",
  library: ["M4 19V5a2 2 0 0 1 2-2h13.4a.6.6 0 0 1 .6.6v13.114", "M8 3v16", "M4 19a2 2 0 1 0 4 0v-1H4v1z", "M12 3h8M12 7h8M12 11h5"],
  hardDrive: ["M22 12H2", "M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 17.11 4H6.89a2 2 0 0 0-1.78 1.11z", "M6 16h.01M10 16h.01"],
  key: ["M21 2l-2 2m-7.61 7.61a5.5 5.5 0 1 1-7.778 7.778 5.5 5.5 0 0 1 7.777-7.777zm0 0L15.5 7.5m0 0 3 3L22 7l-3-3m-3.5 3.5L19 4"],
  activity: "M22 12h-4l-3 9L9 3l-3 9H2",
  download: ["M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4", "M7 10l5 5 5-5", "M12 15V3"],
  upload: ["M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4", "M17 8l-5-5-5 5", "M12 3v12"],
  person: ["M20 21v-2a4 4 0 0 0-4-4H8a4 4 0 0 0-4 4v2", "M12 11a4 4 0 1 0 0-8 4 4 0 0 0 0 8z"],
  check: "M20 6 9 17l-5-5",
  chevL: "M15 18l-6-6 6-6",
  pause: "M6 4h4v16H6zM14 4h4v16h-4z",
  skipB: ["M19 20 9 12l10-8v16z", "M5 4v16"],
  skipF: ["M5 4l10 8L5 20V4z", "M19 4v16"],
  vol2: ["M11 5L6 9H2v6h4l5 4V5z", "M19.07 4.93a10 10 0 0 1 0 14.14", "M15.54 8.46a5 5 0 0 1 0 7.07"],
  vol1: ["M11 5L6 9H2v6h4l5 4V5z", "M15.54 8.46a5 5 0 0 1 0 7.07"],
  vol0: ["M11 5L6 9H2v6h4l5 4V5z", "M23 9l-6 6", "M17 9l6 6"],
  cc: ["M2 4h20v16H2z", "M7 12h4", "M13 12h4", "M7 16h2", "M11 16h6"],
  cast: ["M2 16.1A5 5 0 0 1 5.9 20", "M2 12.05A9 9 0 0 1 9.95 20", "M2 8V6a2 2 0 0 1 2-2h16a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2h-6", "M2 20h.01"],
  pip: ["M21 3H3v13h5", "M10 17h11V9H10v8z"],
  x: "M18 6 6 18M6 6l12 12",
  maximize: ["M8 3H5a2 2 0 0 0-2 2v3", "M21 8V5a2 2 0 0 0-2-2h-3", "M3 16v3a2 2 0 0 0 2 2h3", "M16 21h3a2 2 0 0 0 2-2v-3"],
};

// ─── Types ────────────────────────────────────────────────────────────────────
type RailId = "home" | "movies" | "tv" | "search" | "jobs" | "admin";

interface PanelItem {
  id: string;
  label: string;
  // count → GET /v1/{collection}?filter=… totalSize
  count?: number;
  dot?: "running" | "failed" | "new";
}
interface PanelGroup {
  label?: string;
  items: PanelItem[];
}

// Panel items are derived from API resources/filters described in the spec
const PANEL: Record<RailId, PanelGroup[]> = {
  home: [
    {
      items: [
        { id: "home/cw",      label: "Continue Watching", count: 4 },   // GET /v1/users/me/continueWatching
        { id: "home/nextup",  label: "Next Up",            count: 2 },   // reason=NEXT_UP from above
        { id: "home/recent",  label: "Recently Added",     count: 12 },  // GET /v1/movies?orderBy=createTime desc
        { id: "home/fav",     label: "Favorites",          count: 7 },   // GET /v1/users/me/watchStates?filter=favorite=true
      ],
    },
  ],
  movies: [
    {
      items: [
        { id: "movies/all",       label: "All Movies",       count: 247 }, // GET /v1/movies
        { id: "movies/recent",    label: "Recently Added",   dot: "new" }, // orderBy=createTime desc
        { id: "movies/unwatched", label: "Unwatched",        count: 183 }, // filter=userState.played=false
        { id: "movies/fav",       label: "Favorites",        count: 31  }, // watchStates filter=favorite=true
      ],
    },
    {
      label: "Filter by",   // AIP-160 filters on GET /v1/movies
      items: [
        { id: "movies/genre",  label: "Genre"      },  // genres:"Science Fiction"
        { id: "movies/year",   label: "Release Year" }, // releaseDate >= "2020-01-01"
        { id: "movies/codec",  label: "Codec"      },  // source.video.codec = "hevc"
        { id: "movies/hdr",    label: "HDR"        },  // playback.dynamicRanges:HDR10
      ],
    },
  ],
  tv: [
    {
      items: [
        { id: "tv/all",        label: "All Shows",   count: 84 }, // GET /v1/tvShows
        { id: "tv/continuing", label: "Continuing",  count: 18, dot: "new" }, // filter=status=RETURNING
        { id: "tv/unwatched",  label: "Unwatched",   count: 61 }, // userState.unwatchedEpisodeCount > 0
        { id: "tv/fav",        label: "Favorites",   count: 14 }, // watchStates filter=favorite=true
      ],
    },
    {
      label: "Filter by",
      items: [
        { id: "tv/network", label: "Network"  }, // networks:"HBO"
        { id: "tv/genre",   label: "Genre"    }, // genres:"Drama"
        { id: "tv/status",  label: "Status"   }, // status=ENDED | RETURNING
      ],
    },
  ],
  search: [
    {  // GET /v1:search?types=…
      items: [
        { id: "search/all",     label: "All Types"   },
        { id: "search/movies",  label: "Movies"      }, // types=MOVIE
        { id: "search/tv",      label: "TV Shows"    }, // types=TV_SHOW
        { id: "search/ep",      label: "Episodes"    }, // types=EPISODE
        { id: "search/people",  label: "People"      }, // types=PERSON
      ],
    },
    {
      label: "Typeahead",  // GET /v1:searchSuggest
      items: [
        { id: "search/r1", label: "Bryan Cranston" },
        { id: "search/r2", label: "Breaking Bad"   },
        { id: "search/r3", label: "Dune"           },
      ],
    },
  ],
  jobs: [
    {  // GET /v1/transcodeJobs?filter=state=…
      items: [
        { id: "jobs/active",   label: "Active",   count: 2,    dot: "running" }, // state=RUNNING
        { id: "jobs/queued",   label: "Queued",   count: 4    },                  // state=QUEUED
        { id: "jobs/history",  label: "History",  count: 1891 },                  // state=SUCCEEDED
        { id: "jobs/failed",   label: "Failed",   count: 3,    dot: "failed"  }, // state=FAILED
      ],
    },
    {
      label: "Workers",  // GET /v1/workers, /v1/workerPools
      items: [
        { id: "jobs/workers", label: "Workers",      count: 3 },
        { id: "jobs/pools",   label: "Worker Pools", count: 2 },
      ],
    },
    {
      label: "Config",  // GET /v1/transcodeProfiles, GET /v1/transcodeCapabilities
      items: [
        { id: "jobs/profiles",      label: "Transcode Profiles", count: 5 },
        { id: "jobs/capabilities",  label: "Capabilities"                  },
      ],
    },
  ],
  admin: [
    {  // Various admin resources
      items: [
        { id: "admin/libraries", label: "Libraries",       count: 3 }, // GET /v1/libraries
        { id: "admin/storage",   label: "Storage",         count: 2 }, // GET /v1/storageLocations
        { id: "admin/streams",   label: "Active Streams",  count: 2, dot: "running" }, // GET /v1/playbackSessions
        { id: "admin/users",     label: "Users",           count: 6 }, // GET /v1/users
      ],
    },
    {
      label: "System",
      items: [
        { id: "admin/settings", label: "Server Settings" }, // GET /v1/settings
        { id: "admin/health",   label: "Health"          }, // GET /v1/health
        { id: "admin/apikeys",  label: "API Keys"        }, // GET /v1/users/{user}/apiKeys
        { id: "admin/export",   label: "Export / Import" }, // GET /v1/exports, /v1/imports
      ],
    },
  ],
};

const RAIL_ITEMS: { id: RailId; icon: string | string[]; label: string }[] = [
  { id: "home",    icon: P.home,     label: "Home"      },
  { id: "movies",  icon: P.film,     label: "Movies"    },
  { id: "tv",      icon: P.tv,       label: "TV Shows"  },
  { id: "search",  icon: P.search,   label: "Search"    },
  { id: "jobs",    icon: P.cpu,      label: "Jobs"      },
  { id: "admin",   icon: P.settings, label: "Admin"     },
];

// ─── Data ─────────────────────────────────────────────────────────────────────
// Movies — from GET /v1/movies (PlaybackInfo.state, WatchState.percentComplete)
const MOVIES = [
  { id: "m_a1", title: "Poor Things",                year: 2023, runtime: "2h 21m", resolution: "4K",     codec: "H.265", sizeMb: 48200,  status: "READY",        played: false, pct: 0,   poster: "https://images.unsplash.com/photo-1524712245354-2c4e5e7121c0?w=300&h=450&fit=crop&auto=format", added: "Dec 8" },
  { id: "m_a2", title: "Past Lives",                 year: 2023, runtime: "1h 46m", resolution: "1080p",  codec: "H.265", sizeMb: 12100,  status: "READY",        played: true,  pct: 100, poster: "https://images.unsplash.com/photo-1489599849927-2ee91cede3ba?w=300&h=450&fit=crop&auto=format", added: "Dec 6" },
  { id: "m_a3", title: "Zone of Interest",           year: 2023, runtime: "1h 45m", resolution: "4K",     codec: "H.265", sizeMb: 41700,  status: "READY",        played: false, pct: 0,   poster: "https://images.unsplash.com/photo-1485846234645-a62644f84728?w=300&h=450&fit=crop&auto=format", added: "Dec 5" },
  { id: "m_a4", title: "Oppenheimer",                year: 2023, runtime: "3h 0m",  resolution: "4K HDR", codec: "H.265", sizeMb: 89400,  status: "TRANSCODING",  played: false, pct: 0,   poster: "https://images.unsplash.com/photo-1507525428034-b723cf961d3e?w=300&h=450&fit=crop&auto=format", added: "Dec 4" },
  { id: "m_a5", title: "All of Us Strangers",        year: 2023, runtime: "1h 45m", resolution: "1080p",  codec: "H.265", sizeMb: 9800,   status: "READY",        played: true,  pct: 100, poster: "https://images.unsplash.com/photo-1536440136628-849c177e76a1?w=300&h=450&fit=crop&auto=format", added: "Dec 3" },
  { id: "m_a6", title: "Saltburn",                   year: 2023, runtime: "2h 11m", resolution: "4K",     codec: "H.265", sizeMb: 52300,  status: "READY",        played: false, pct: 0,   poster: "https://images.unsplash.com/photo-1542204165-65bf26472b9b?w=300&h=450&fit=crop&auto=format", added: "Dec 2" },
  { id: "m_a7", title: "Dune: Part Two",             year: 2024, runtime: "2h 46m", resolution: "4K HDR", codec: "H.265", sizeMb: 94100,  status: "READY",        played: false, pct: 62,  poster: "https://images.unsplash.com/photo-1451187580459-43490279c0fa?w=300&h=450&fit=crop&auto=format", added: "Nov 29" },
  { id: "m_a8", title: "Priscilla",                  year: 2023, runtime: "1h 53m", resolution: "1080p",  codec: "H.264", sizeMb: 11200,  status: "STALE",        played: true,  pct: 100, poster: "https://images.unsplash.com/photo-1517604931442-7e0c8ed2963c?w=300&h=450&fit=crop&auto=format", added: "Nov 26" },
  { id: "m_a9", title: "Anatomy of a Fall",          year: 2023, runtime: "2h 32m", resolution: "1080p",  codec: "H.265", sizeMb: 18900,  status: "READY",        played: false, pct: 0,   poster: "https://images.unsplash.com/photo-1547036967-23d11aacaee0?w=300&h=450&fit=crop&auto=format", added: "Nov 22" },
  { id: "m_aa", title: "May December",               year: 2023, runtime: "1h 53m", resolution: "1080p",  codec: "H.265", sizeMb: 13400,  status: "NOT_TRANSCODED",played: false, pct: 0,   poster: "https://images.unsplash.com/photo-1503095396549-807759245b35?w=300&h=450&fit=crop&auto=format", added: "Nov 20" },
];

// Continue Watching — from GET /v1/users/me/continueWatching
const CW_ITEMS = [
  { id: "ep_2b91xc", type: "episode",  title: "Breaking Bad",   sub: "S01E05 · Gray Matter",              pct: 45, remaining: "26 min left", backdrop: "https://images.unsplash.com/photo-1594908900066-3f47337549d8?w=640&h=360&fit=crop&auto=format" },
  { id: "m_9x2f01",  type: "movie",    title: "Dune: Part Two", sub: "2024 · 4K HDR",                    pct: 62, remaining: "1h 3m left",  backdrop: "https://images.unsplash.com/photo-1451187580459-43490279c0fa?w=640&h=360&fit=crop&auto=format" },
  { id: "ep_7k12qp", type: "episode",  title: "The Bear",       sub: "S03E01 · Tomorrow",                pct: 18, remaining: "31 min left", backdrop: "https://images.unsplash.com/photo-1414235077428-338989a2e8c0?w=640&h=360&fit=crop&auto=format" },
  { id: "ep_9f2a1b", type: "episode",  title: "Slow Horses",    sub: "S04E02 · Fly Paper",               pct: 7,  remaining: "43 min left", backdrop: "https://images.unsplash.com/photo-1513759565286-20e9c5fad06b?w=640&h=360&fit=crop&auto=format" },
];

// TV Shows — from GET /v1/tvShows (PlaybackRollup, SeriesUserState)
const TV_SHOWS = [
  { id: "tv_bb01", title: "Breaking Bad",   years: "2008–2013", networks: "AMC",      episodes: 62,  ready: 62,  unwatched: 57, status: "ENDED",     poster: "https://images.unsplash.com/photo-1594908900066-3f47337549d8?w=300&h=450&fit=crop&auto=format", nextEp: "S01E05" },
  { id: "tv_sh01", title: "Slow Horses",    years: "2022–",     networks: "Apple TV+", episodes: 24,  ready: 24,  unwatched: 2,  status: "RETURNING", poster: "https://images.unsplash.com/photo-1513759565286-20e9c5fad06b?w=300&h=450&fit=crop&auto=format", nextEp: "S04E02" },
  { id: "tv_be01", title: "The Bear",       years: "2022–",     networks: "FX",       episodes: 28,  ready: 18,  unwatched: 18, status: "RETURNING", poster: "https://images.unsplash.com/photo-1414235077428-338989a2e8c0?w=300&h=450&fit=crop&auto=format", nextEp: "S03E01" },
  { id: "tv_sc01", title: "Succession",     years: "2018–2023", networks: "HBO",      episodes: 39,  ready: 39,  unwatched: 0,  status: "ENDED",     poster: "https://images.unsplash.com/photo-1604537372136-89b3dae196e3?w=300&h=450&fit=crop&auto=format", nextEp: null },
  { id: "tv_sb01", title: "Severance",      years: "2022–",     networks: "Apple TV+", episodes: 19,  ready: 19,  unwatched: 9,  status: "RETURNING", poster: "https://images.unsplash.com/photo-1497366216548-37526070297c?w=300&h=450&fit=crop&auto=format", nextEp: "S02E01" },
  { id: "tv_wh01", title: "The White Lotus",years: "2021–",     networks: "HBO",      episodes: 14,  ready: 7,   unwatched: 14, status: "RETURNING", poster: "https://images.unsplash.com/photo-1506905925346-21bda4d32df4?w=300&h=450&fit=crop&auto=format", nextEp: "S01E01" },
];

// Transcode jobs — from GET /v1/transcodeJobs
const JOBS = [
  { id: "j_01", item: "Oppenheimer (2023)",    taskType: "VIDEO_RENDITION",  profile: "H.265 4K SDR",    state: "RUNNING",   pct: 67, worker: "w_local_01",  pri: 5, created: "10:14", eta: "14 min", bytes: "89.4 GB" },
  { id: "j_02", item: "Poor Things (2023)",    taskType: "VIDEO_RENDITION",  profile: "H.265 1080p SDR", state: "RUNNING",   pct: 23, worker: "w_remote_02", pri: 5, created: "10:08", eta: "31 min", bytes: "48.2 GB" },
  { id: "j_03", item: "Oppenheimer (2023)",    taskType: "AUDIO_RENDITION",  profile: "AAC Stereo",      state: "QUEUED",    pct: 0,  worker: "—",           pri: 5, created: "10:14", eta: null,     bytes: null },
  { id: "j_04", item: "Slow Horses S04E01",    taskType: "VIDEO_RENDITION",  profile: "H.265 1080p SDR", state: "QUEUED",    pct: 0,  worker: "—",           pri: 3, created: "09:52", eta: null,     bytes: null },
  { id: "j_05", item: "Slow Horses S04E02",    taskType: "VIDEO_RENDITION",  profile: "H.265 1080p SDR", state: "QUEUED",    pct: 0,  worker: "—",           pri: 3, created: "09:52", eta: null,     bytes: null },
  { id: "j_06", item: "Zone of Interest",      taskType: "VIDEO_RENDITION",  profile: "H.265 4K SDR",    state: "COMPLETED", pct: 100,worker: "w_local_01",  pri: 4, created: "08:31", eta: null,     bytes: "41.7 GB" },
  { id: "j_07", item: "Past Lives (2023)",      taskType: "TRANSCRIPTION",    profile: "Whisper large-v3",state: "FAILED",    pct: 44, worker: "w_remote_02", pri: 2, created: "08:15", eta: null,     bytes: null },
  { id: "j_08", item: "All of Us Strangers",   taskType: "TRICKPLAY",        profile: "320px tiles",     state: "COMPLETED", pct: 100,worker: "w_local_01",  pri: 1, created: "07:44", eta: null,     bytes: null },
  { id: "j_09", item: "Saltburn (2023)",        taskType: "MARKER_DETECTION", profile: "Intro + Credits", state: "COMPLETED", pct: 100,worker: "w_local_01",  pri: 1, created: "07:30", eta: null,     bytes: null },
];

// Active streams — from GET /v1/playbackSessions?filter=state=PLAYING OR state=PAUSED
const STREAMS = [
  { id: "ps_1", user: "Aaron",  init: "A", userColor: "#6366F1", item: "Breaking Bad",    sub: "S01E05 · Gray Matter", device: "Apple TV 4K",    profile: "H.265 4K",    bitrate: "28.4 Mbps", pos: "21:24", dur: "47:12", posRatio: 0.452, state: "PLAYING", ip: "192.168.1.42", since: "10:03" },
  { id: "ps_2", user: "Clara",  init: "C", userColor: "#34C97A", item: "Dune: Part Two",  sub: "2024 · 4K HDR",        device: "iPhone 15 Pro",  profile: "H.265 1080p", bitrate: "12.1 Mbps", pos: "1:43:17",dur: "2:46:08",posRatio: 0.621, state: "PAUSED",  ip: "192.168.1.71", since: "09:47" },
];

// Workers — from GET /v1/workers
const WORKERS = [
  { id: "w_local_01",  name: "Built-in Worker",    pool: null,         state: "IDLE",    tasks: 1, maxTasks: 4, accel: "VAAPI · Intel UHD 770",    lastSeen: "just now" },
  { id: "w_remote_02", name: "GPU Tower",           pool: null,         state: "BUSY",    tasks: 1, maxTasks: 8, accel: "NVENC · RTX 4070",          lastSeen: "just now" },
  { id: "w_k8s_03",    name: "gpu-pool · pod-7f3a", pool: "gpu-pool",   state: "OFFLINE", tasks: 0, maxTasks: 8, accel: "NVENC · L4",                 lastSeen: "4h ago" },
];

// Libraries — from GET /v1/libraries
const LIBRARIES = [
  { id: "lib_movies", name: "Movies",   type: "MOVIE",    paths: ["/media/movies"],         items: 247, size: "3.2 TB", scanState: "IDLE",    lastScan: "2 min ago" },
  { id: "lib_tv",     name: "TV Shows", type: "TV_SHOW",  paths: ["/media/tv"],             items: 1204,size: "8.9 TB", scanState: "IDLE",    lastScan: "2 min ago" },
  { id: "lib_extra",  name: "Extras",   type: "MOVIE",    paths: ["/media/extras", "/nas/extras"], items: 31, size: "420 GB", scanState: "SCANNING", lastScan: "running" },
];

// ─── Helpers ──────────────────────────────────────────────────────────────────
function fmt(mb: number) {
  if (mb >= 1000000) return `${(mb / 1000000).toFixed(1)} TB`;
  if (mb >= 1000)    return `${(mb / 1000).toFixed(1)} GB`;
  return `${mb} MB`;
}

function Avatar({ init, color, size = 24 }: { init: string; color: string; size?: number }) {
  return (
    <span className="inline-flex items-center justify-center rounded-full font-semibold flex-shrink-0 text-white"
      style={{ width: size, height: size, fontSize: size * 0.42, background: color, borderRadius: "50%" }}>
      {init}
    </span>
  );
}

function StateTag({ state }: { state: string }) {
  const s: Record<string, { bg: string; color: string; pulse?: boolean }> = {
    RUNNING:       { bg: C.successBg, color: C.success, pulse: true },
    PLAYING:       { bg: C.successBg, color: C.success, pulse: true },
    QUEUED:        { bg: C.faint,     color: C.muted },
    COMPLETED:     { bg: C.faint,     color: C.muted },
    FAILED:        { bg: C.dangerBg,  color: C.danger },
    PAUSED:        { bg: C.warnBg,    color: C.warn },
    IDLE:          { bg: C.faint,     color: C.muted },
    BUSY:          { bg: C.successBg, color: C.success, pulse: true },
    OFFLINE:       { bg: C.faint,     color: C.muted },
    SCANNING:      { bg: "rgba(99,102,241,0.14)", color: C.blue, pulse: true },
    READY:         { bg: C.faint,     color: C.fg },
    TRANSCODING:   { bg: "rgba(99,102,241,0.14)", color: C.blue, pulse: true },
    NOT_TRANSCODED:{ bg: C.faint,     color: C.muted },
    STALE:         { bg: C.warnBg,    color: C.warn },
    RETURNING:     { bg: C.successBg, color: C.success },
    ENDED:         { bg: C.faint,     color: C.muted },
  };
  const st = s[state] ?? { bg: C.faint, color: C.muted };
  return (
    <span className="inline-flex items-center gap-1 text-[11px] font-semibold px-1.5 py-px"
      style={{ background: st.bg, color: st.color, borderRadius: 2 }}>
      {st.pulse && <span className="w-1 h-1 rounded-full animate-pulse" style={{ background: st.color }} />}
      {state}
    </span>
  );
}

function Th({ ch, right }: { ch: React.ReactNode; right?: boolean }) {
  return (
    <th className={`px-3 py-2 text-[10px] font-semibold uppercase tracking-widest whitespace-nowrap select-none ${right ? "text-right" : "text-left"}`}
      style={{ color: C.muted, background: C.panel, borderBottom: `1px solid ${C.border}` }}>
      {ch}
    </th>
  );
}
function Td({ ch, right, mono, cls = "" }: { ch: React.ReactNode; right?: boolean; mono?: boolean; cls?: string }) {
  return (
    <td className={`px-3 ${right ? "text-right" : ""} ${mono ? "tabular-nums" : ""} ${cls}`} style={{ color: C.fg }}>
      {ch}
    </td>
  );
}

// ─── Poster card (movies + tv) ────────────────────────────────────────────────
function PosterCard({ title, year, resolution, status, played, pct, poster, nextEp, unwatched, episodes, ready, onPlay }: {
  title: string; year: number | string; resolution?: string; status: string;
  played?: boolean; pct?: number; poster: string;
  nextEp?: string | null; unwatched?: number; episodes?: number; ready?: number;
  onPlay?: () => void;
}) {
  const [hov, setHov] = useState(false);
  const isTV = unwatched !== undefined;
  return (
    <div className="flex-shrink-0 cursor-pointer" style={{ width: 148 }}
      onMouseEnter={() => setHov(true)} onMouseLeave={() => setHov(false)}>
      {/* Poster */}
      <div className="relative overflow-hidden" style={{ aspectRatio: "2/3", borderRadius: 4, background: C.card }}>
        <img src={poster} alt={title} className="w-full h-full object-cover transition-transform duration-200"
          style={{ transform: hov ? "scale(1.04)" : "scale(1)" }} />
        {/* Gradient overlay always present for bottom legibility */}
        <div className="absolute inset-0" style={{ background: "linear-gradient(to top, rgba(11,14,21,0.85) 0%, transparent 45%)" }} />

        {/* Status badge top-right */}
        {status === "TRANSCODING" && (
          <div className="absolute top-2 right-2">
            <span className="text-[10px] font-semibold px-1.5 py-0.5 flex items-center gap-1"
              style={{ background: "rgba(79,132,232,0.85)", color: "#fff", borderRadius: 2 }}>
              <span className="w-1 h-1 rounded-full bg-white animate-pulse" />ENCODING
            </span>
          </div>
        )}
        {status === "NOT_TRANSCODED" && (
          <div className="absolute top-2 right-2">
            <span className="text-[10px] font-semibold px-1.5 py-0.5" style={{ background: C.faint, color: C.muted, borderRadius: 2 }}>NO FILE</span>
          </div>
        )}
        {status === "STALE" && (
          <div className="absolute top-2 right-2">
            <span className="text-[10px] font-semibold px-1.5 py-0.5" style={{ background: C.warnBg, color: C.warn, borderRadius: 2 }}>STALE</span>
          </div>
        )}
        {isTV && unwatched! > 0 && nextEp && (
          <div className="absolute top-2 left-2">
            <span className="text-[10px] font-semibold px-1.5 py-0.5" style={{ background: C.blue, color: "#fff", borderRadius: 2 }}>{nextEp}</span>
          </div>
        )}
        {!isTV && played && (
          <div className="absolute top-2 left-2">
            <span className="text-[10px] font-semibold px-1.5 py-0.5" style={{ background: C.faint, color: C.muted, borderRadius: 2 }}>WATCHED</span>
          </div>
        )}

        {/* Play overlay on hover */}
        <div className="absolute inset-0 flex items-center justify-center transition-opacity duration-150"
          style={{ opacity: hov ? 1 : 0 }} onClick={onPlay}>
          <div className="w-10 h-10 rounded-full flex items-center justify-center"
            style={{ background: "rgba(79,132,232,0.85)", border: "1px solid rgba(255,255,255,0.3)" }}>
            <SvgFill d={P.play} size={14} />
          </div>
        </div>

        {/* In-progress bar at bottom */}
        {pct !== undefined && pct > 0 && pct < 100 && (
          <div className="absolute bottom-0 left-0 right-0 h-0.5" style={{ background: C.faint }}>
            <div className="h-full" style={{ width: `${pct}%`, background: C.blue }} />
          </div>
        )}

        {/* TV: ready/total at bottom */}
        {isTV && (
          <div className="absolute bottom-0 left-0 right-0 h-0.5" style={{ background: C.faint }}>
            <div className="h-full" style={{ width: `${Math.round((ready! / episodes!) * 100)}%`, background: ready === episodes ? C.muted : C.blue }} />
          </div>
        )}
      </div>

      {/* Info below card */}
      <div className="mt-2 px-0.5 space-y-0.5">
        <p className="text-[12px] font-medium leading-tight truncate" style={{ color: hov ? C.blue : C.fg }}>{title}</p>
        <div className="flex items-center gap-1.5">
          <span className="text-[11px]" style={{ color: C.muted }}>{year}</span>
          {resolution && (
            <span className="text-[10px] font-semibold px-1 py-px" style={{ background: C.faint, color: C.muted, borderRadius: 2 }}>{resolution}</span>
          )}
          {isTV && unwatched! > 0 && (
            <span className="text-[10px] font-semibold px-1 py-px" style={{ background: C.blueBg, color: C.blue, borderRadius: 2 }}>
              {unwatched} new
            </span>
          )}
        </div>
      </div>
    </div>
  );
}

// ─── Backdrop card for Continue Watching ─────────────────────────────────────
function BackdropCard({ item }: { item: typeof CW_ITEMS[0] }) {
  const [hov, setHov] = useState(false);
  const { play } = React.useContext(PlayerContext);
  return (
    <div className="flex-shrink-0 cursor-pointer" style={{ width: 260 }}
      onMouseEnter={() => setHov(true)} onMouseLeave={() => setHov(false)}>
      <div className="relative overflow-hidden" style={{ aspectRatio: "16/9", borderRadius: 4, background: C.card }}>
        <img src={item.backdrop} alt={item.title} className="w-full h-full object-cover transition-transform duration-200"
          style={{ transform: hov ? "scale(1.03)" : "scale(1)" }} />
        <div className="absolute inset-0" style={{ background: "linear-gradient(to top, rgba(11,14,21,0.92) 0%, transparent 60%)" }} />

        {/* Play overlay */}
        <div className="absolute inset-0 flex items-center justify-center transition-opacity duration-150"
          style={{ opacity: hov ? 1 : 0 }} onClick={() => play(cwToNowPlaying(item))}>
          <div className="w-10 h-10 rounded-full flex items-center justify-center"
            style={{ background: "rgba(79,132,232,0.85)", border: "1px solid rgba(255,255,255,0.3)" }}>
            <SvgFill d={P.play} size={14} />
          </div>
        </div>

        {/* Bottom info */}
        <div className="absolute bottom-0 left-0 right-0 p-2.5">
          <p className="text-[12px] font-semibold leading-tight truncate" style={{ color: C.fg }}>{item.title}</p>
          <p className="text-[11px] mt-0.5 truncate" style={{ color: C.muted }}>{item.sub}</p>
          {/* Progress bar */}
          <div className="mt-2 h-px" style={{ background: C.faint }}>
            <div className="h-full" style={{ width: `${item.pct}%`, background: C.blue }} />
          </div>
          <p className="text-[10px] mt-1" style={{ color: C.muted }}>{item.remaining}</p>
        </div>
      </div>
    </div>
  );
}

// ─── Section views ─────────────────────────────────────────────────────────────

function HomeView() {
  const { play } = React.useContext(PlayerContext);
  return (
    <div className="flex-1 overflow-y-auto p-5 space-y-7" style={{ background: C.surface }}>
      {/* Stat tiles — derived from GET /v1/movies (totalSize), /v1/tvShows, /v1/playbackSessions, /v1/transcodeJobs */}
      <div className="grid grid-cols-4 gap-3">
        {[
          { label: "Movies",         value: "247",  sub: "3.2 TB",           accent: false },
          { label: "TV Shows",       value: "84",   sub: "1,204 episodes",   accent: false },
          { label: "Active Streams", value: "2",    sub: "of 4 per user",    accent: true  },
          { label: "Jobs Running",   value: "2",    sub: "4 queued",         accent: true  },
        ].map(s => (
          <div key={s.label} className="p-3 border" style={{ background: C.card, border: `1px solid ${C.border}`, borderRadius: 4 }}>
            <p className="text-[10px] font-semibold uppercase tracking-widest mb-1.5" style={{ color: C.muted }}>{s.label}</p>
            <p className="text-[22px] font-semibold tabular-nums leading-none" style={{ color: s.accent ? C.blue : C.fg }}>{s.value}</p>
            <p className="text-[11px] mt-1.5" style={{ color: C.muted }}>{s.sub}</p>
          </div>
        ))}
      </div>

      {/* Continue Watching — GET /v1/users/me/continueWatching */}
      <section>
        <h2 className="text-[10px] font-semibold uppercase tracking-widest mb-3" style={{ color: C.muted }}>Continue Watching</h2>
        <div className="flex gap-3 overflow-x-auto pb-1">
          {CW_ITEMS.map(it => <BackdropCard key={it.id} item={it} />)}
        </div>
      </section>

      {/* Recently Added — GET /v1/movies?orderBy=createTime desc */}
      <section>
        <h2 className="text-[10px] font-semibold uppercase tracking-widest mb-3" style={{ color: C.muted }}>Recently Added</h2>
        <div className="flex gap-3 overflow-x-auto pb-1">
          {MOVIES.slice(0, 8).map(m => (
            <PosterCard key={m.id} title={m.title} year={m.year} resolution={m.resolution}
              status={m.status} played={m.played} pct={m.pct} poster={m.poster}
              onPlay={() => play(movieToNowPlaying(m))} />
          ))}
        </div>
      </section>

      {/* Active jobs mini — GET /v1/transcodeJobs?filter=state=RUNNING OR state=QUEUED */}
      <section>
        <h2 className="text-[10px] font-semibold uppercase tracking-widest mb-3" style={{ color: C.muted }}>Active Jobs</h2>
        <div className="border overflow-hidden" style={{ border: `1px solid ${C.border}`, borderRadius: 4 }}>
          {JOBS.filter(j => j.state === "RUNNING" || j.state === "QUEUED").map((j, i) => (
            <div key={j.id} className="flex items-center gap-3 px-3 py-2.5"
              style={{ borderTop: i > 0 ? `1px solid ${C.border}` : "none", background: C.card }}>
              <span className="w-1.5 h-1.5 rounded-full flex-shrink-0"
                style={{ background: j.state === "RUNNING" ? C.success : C.muted }} />
              <div className="flex-1 min-w-0">
                <p className="text-[12px] font-medium truncate" style={{ color: C.fg }}>{j.item}</p>
                <p className="text-[11px]" style={{ color: C.muted }}>{j.taskType} · {j.profile}</p>
              </div>
              <div className="flex items-center gap-2 flex-shrink-0">
                <div className="w-20 h-px" style={{ background: C.faint }}>
                  <div className="h-full" style={{ width: `${j.pct}%`, background: C.blue }} />
                </div>
                <span className="text-[11px] tabular-nums w-7 text-right" style={{ color: C.muted }}>{j.pct}%</span>
              </div>
              {j.eta && <span className="text-[11px] flex-shrink-0" style={{ color: C.muted }}>{j.eta}</span>}
            </div>
          ))}
        </div>
      </section>
    </div>
  );
}

function MediaGridView({ items, label, count, sub }: { items: typeof MOVIES; label: string; count: number; sub: string }) {
  const { play } = React.useContext(PlayerContext);
  return (
    <div className="flex-1 flex flex-col min-h-0" style={{ background: C.surface }}>
      <div className="flex items-center justify-between px-5 py-3 flex-shrink-0 border-b" style={{ borderColor: C.border, background: C.card }}>
        <div>
          <h1 className="text-[14px] font-semibold" style={{ color: C.fg }}>{label}</h1>
          <p className="text-[11px] mt-0.5" style={{ color: C.muted }}>{count} titles · {sub}</p>
        </div>
        <div className="flex items-center gap-2">
          <button className="flex items-center gap-1.5 text-[12px] font-medium px-3 py-1.5 border"
            style={{ color: C.muted, borderColor: C.border, borderRadius: 4, background: C.card }}>
            <Svg d={P.filter} size={13} /> Filter
          </button>
          <button className="flex items-center gap-1.5 text-[12px] font-medium px-3 py-1.5 text-white"
            style={{ background: C.blue, borderRadius: 4 }}>
            <Svg d={P.plus} size={13} sw={2} /> Scan Library
          </button>
        </div>
      </div>
      <div className="flex-1 overflow-y-auto p-5">
        {/* Poster grid — each card maps to one Movie or TvShow resource */}
        <div className="flex flex-wrap gap-4">
          {items.map(m => (
            <PosterCard key={m.id} title={m.title} year={m.year} resolution={(m as any).resolution}
              status={m.status} played={(m as any).played} pct={(m as any).pct} poster={m.poster}
              onPlay={() => play(movieToNowPlaying(m as typeof MOVIES[0]))} />
          ))}
        </div>
      </div>
    </div>
  );
}

function TvGridView() {
  const { play } = React.useContext(PlayerContext);
  return (
    <div className="flex-1 flex flex-col min-h-0" style={{ background: C.surface }}>
      <div className="flex items-center justify-between px-5 py-3 flex-shrink-0 border-b" style={{ borderColor: C.border, background: C.card }}>
        <div>
          <h1 className="text-[14px] font-semibold" style={{ color: C.fg }}>All Shows</h1>
          <p className="text-[11px] mt-0.5" style={{ color: C.muted }}>84 shows · 8.9 TB</p>
        </div>
        <div className="flex items-center gap-2">
          <button className="flex items-center gap-1.5 text-[12px] font-medium px-3 py-1.5 border"
            style={{ color: C.muted, borderColor: C.border, borderRadius: 4, background: C.card }}>
            <Svg d={P.filter} size={13} /> Filter
          </button>
        </div>
      </div>
      <div className="flex-1 overflow-y-auto p-5">
        <div className="flex flex-wrap gap-4">
          {TV_SHOWS.map(s => (
            <PosterCard key={s.id} title={s.title} year={s.years} status={s.status}
              poster={s.poster} nextEp={s.nextEp} unwatched={s.unwatched}
              episodes={s.episodes} ready={s.ready}
              onPlay={() => play({
                id: s.id, type: "episode",
                title: s.title, subtitle: `${s.nextEp} · Next episode`,
                duration: 47 * 60, startPos: 0,
                backdrop: s.poster, poster: s.poster, resolution: "1080p",
                audioTracks: ["English 5.1"], subtitleTracks: ["Off", "English"],
                hasIntro: true,
              })} />
          ))}
        </div>
      </div>
    </div>
  );
}

function JobsView({ panelItem }: { panelItem: string }) {
  const stateFilter: Record<string, string[]> = {
    "jobs/active":  ["RUNNING"],
    "jobs/queued":  ["QUEUED"],
    "jobs/failed":  ["FAILED"],
    "jobs/history": ["COMPLETED", "FAILED", "CANCELLED"],
  };
  const filter = stateFilter[panelItem] ?? ["RUNNING", "QUEUED", "COMPLETED", "FAILED"];
  const rows = JOBS.filter(j => filter.includes(j.state));
  const [hov, setHov] = useState<string | null>(null);

  return (
    <div className="flex-1 flex flex-col min-h-0" style={{ background: C.surface }}>
      <div className="flex items-center justify-between px-5 py-3 flex-shrink-0 border-b" style={{ borderColor: C.border, background: C.card }}>
        <div>
          <h1 className="text-[14px] font-semibold" style={{ color: C.fg }}>Transcode Jobs</h1>
          <p className="text-[11px] mt-0.5" style={{ color: C.muted }}>
            {JOBS.filter(j => j.state === "RUNNING").length} running · {JOBS.filter(j => j.state === "QUEUED").length} queued · {JOBS.filter(j => j.state === "FAILED").length} failed
          </p>
        </div>
        <div className="flex items-center gap-2">
          <button className="text-[12px] font-medium px-3 py-1.5 border" style={{ color: C.muted, borderColor: C.border, borderRadius: 4 }}>Pause Queue</button>
          <button className="text-[12px] font-medium px-3 py-1.5 text-white" style={{ background: C.blue, borderRadius: 4 }}>New Job</button>
        </div>
      </div>
      <div className="flex-1 overflow-auto">
        <table className="w-full border-collapse">
          <thead className="sticky top-0 z-10">
            <tr>
              {["Item", "Task Type", "Profile", "State", "Progress", "Worker", "Pri", "ETA", "Created"].map((h, i) => (
                <Th key={h} ch={h} right={i === 6} />
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.map(j => (
              <tr key={j.id} onMouseEnter={() => setHov(j.id)} onMouseLeave={() => setHov(null)}
                style={{ background: hov === j.id ? C.cardHover : C.card, height: 48, borderBottom: `1px solid ${C.border}`, cursor: "default" }}>
                <Td ch={
                  <div>
                    <p className="text-[13px] font-medium" style={{ color: C.fg }}>{j.item}</p>
                    {j.bytes && <p className="text-[11px] tabular-nums" style={{ color: C.muted }}>{j.bytes}</p>}
                  </div>
                } />
                <Td ch={<span className="text-[10px] font-semibold px-1.5 py-0.5" style={{ background: C.faint, color: C.muted, borderRadius: 2 }}>{j.taskType}</span>} />
                <Td ch={<span className="text-[12px]" style={{ color: C.muted }}>{j.profile}</span>} />
                <Td ch={<StateTag state={j.state} />} />
                <Td ch={
                  <div className="flex items-center gap-2">
                    <div className="w-20 h-px" style={{ background: C.faint }}>
                      <div className="h-full" style={{ width: `${j.pct}%`, background: j.state === "FAILED" ? C.danger : j.state === "COMPLETED" ? C.muted : C.blue }} />
                    </div>
                    <span className="text-[11px] tabular-nums w-8 text-right" style={{ color: C.muted }}>{j.pct}%</span>
                  </div>
                } />
                <Td ch={<span className="text-[11px] font-mono" style={{ color: C.muted }}>{j.worker}</span>} />
                <Td ch={<span className="text-[12px] tabular-nums" style={{ color: C.muted }}>{j.pri}</span>} right />
                <Td ch={<span className="text-[12px]" style={{ color: j.eta ? C.fg : C.muted }}>{j.eta ?? "—"}</span>} />
                <Td ch={<span className="text-[12px] tabular-nums" style={{ color: C.muted }}>{j.created}</span>} mono />
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

function WorkersView() {
  return (
    <div className="flex-1 flex flex-col min-h-0" style={{ background: C.surface }}>
      <div className="flex items-center justify-between px-5 py-3 flex-shrink-0 border-b" style={{ borderColor: C.border, background: C.card }}>
        <div>
          <h1 className="text-[14px] font-semibold" style={{ color: C.fg }}>Workers</h1>
          <p className="text-[11px] mt-0.5" style={{ color: C.muted }}>2 online · 1 offline</p>
        </div>
      </div>
      <div className="flex-1 overflow-auto">
        <table className="w-full border-collapse">
          <thead className="sticky top-0 z-10">
            <tr>
              {["Worker", "Pool", "State", "Tasks", "Accelerator", "Last Seen"].map(h => <Th key={h} ch={h} />)}
            </tr>
          </thead>
          <tbody>
            {WORKERS.map((w, i) => (
              <tr key={w.id} className="hover:bg-[#212D42] transition-colors"
                style={{ background: C.card, height: 48, borderBottom: `1px solid ${C.border}`, cursor: "default" }}>
                <Td ch={
                  <div>
                    <p className="text-[13px] font-medium" style={{ color: C.fg }}>{w.name}</p>
                    <p className="text-[11px] font-mono" style={{ color: C.muted }}>{w.id}</p>
                  </div>
                } />
                <Td ch={<span className="text-[12px]" style={{ color: C.muted }}>{w.pool ?? "—"}</span>} />
                <Td ch={<StateTag state={w.state} />} />
                <Td ch={
                  <div className="flex items-center gap-2">
                    <span className="text-[12px] tabular-nums" style={{ color: C.fg }}>{w.tasks} / {w.maxTasks}</span>
                    <div className="w-12 h-px" style={{ background: C.faint }}>
                      <div className="h-full" style={{ width: `${(w.tasks / w.maxTasks) * 100}%`, background: C.blue }} />
                    </div>
                  </div>
                } />
                <Td ch={<span className="text-[12px]" style={{ color: C.muted }}>{w.accel}</span>} />
                <Td ch={<span className="text-[12px]" style={{ color: C.muted }}>{w.lastSeen}</span>} />
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

function StreamsView() {
  return (
    <div className="flex-1 flex flex-col min-h-0" style={{ background: C.surface }}>
      <div className="flex items-center justify-between px-5 py-3 flex-shrink-0 border-b" style={{ borderColor: C.border, background: C.card }}>
        <div>
          <h1 className="text-[14px] font-semibold" style={{ color: C.fg }}>Active Streams</h1>
          <p className="text-[11px] mt-0.5" style={{ color: C.muted }}>{STREAMS.length} active · max 4 per user</p>
        </div>
      </div>
      <div className="flex-1 overflow-auto">
        <table className="w-full border-collapse">
          <thead className="sticky top-0 z-10">
            <tr>
              {["User", "Item", "Device", "Quality", "Bitrate", "Position", "State", "IP", "Since", ""].map(h => <Th key={h} ch={h} right={h === "Bitrate"} />)}
            </tr>
          </thead>
          <tbody>
            {STREAMS.map(s => (
              <tr key={s.id} className="hover:bg-[#212D42] transition-colors"
                style={{ background: C.card, height: 52, borderBottom: `1px solid ${C.border}`, cursor: "default" }}>
                <Td ch={
                  <div className="flex items-center gap-2">
                    <Avatar init={s.init} color={s.userColor} size={26} />
                    <span className="text-[13px] font-medium" style={{ color: C.fg }}>{s.user}</span>
                  </div>
                } />
                <Td ch={
                  <div>
                    <p className="text-[13px] font-medium" style={{ color: C.fg }}>{s.item}</p>
                    <p className="text-[11px]" style={{ color: C.muted }}>{s.sub}</p>
                  </div>
                } />
                <Td ch={<span className="text-[12px]" style={{ color: C.muted }}>{s.device}</span>} />
                <Td ch={<span className="text-[12px] font-medium" style={{ color: C.fg }}>{s.profile}</span>} />
                <Td ch={<span className="text-[12px] tabular-nums" style={{ color: C.muted }}>{s.bitrate}</span>} right />
                <Td ch={
                  <div>
                    <p className="text-[12px] tabular-nums" style={{ color: C.fg }}>{s.pos} / {s.dur}</p>
                    <div className="mt-1 w-24 h-px" style={{ background: C.faint }}>
                      <div className="h-full" style={{ width: `${s.posRatio * 100}%`, background: C.blue }} />
                    </div>
                  </div>
                } mono />
                <Td ch={<StateTag state={s.state} />} />
                <Td ch={<span className="text-[11px] font-mono" style={{ color: C.muted }}>{s.ip}</span>} />
                <Td ch={<span className="text-[12px] tabular-nums" style={{ color: C.muted }}>{s.since}</span>} mono />
                <Td cls="pr-4" ch={
                  <button className="text-[11px] font-medium px-2 py-1 border hover:border-[#E05252] hover:text-[#E05252] transition-colors"
                    style={{ color: C.muted, borderColor: C.border, borderRadius: 2 }}>
                    Stop  {/* POST /v1/playbackSessions/{id}:terminate */}
                  </button>
                } />
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

// ─── Add Library modal ────────────────────────────────────────────────────────
interface LibraryDraft {
  display_name: string;
  content_type: "MOVIES" | "TV_SHOWS";
  directories: string[];
  enabled: boolean;
  metadata_language: string;
  id: string;
}

const EMPTY_DRAFT: LibraryDraft = {
  display_name: "",
  content_type: "MOVIES",
  directories: [""],
  enabled: true,
  metadata_language: "",
  id: "",
};

function AddLibraryModal({ onClose, onAdd }: { onClose: () => void; onAdd: (draft: LibraryDraft) => void }) {
  const [draft, setDraft] = useState<LibraryDraft>({ ...EMPTY_DRAFT });
  const [errors, setErrors] = useState<Partial<Record<keyof LibraryDraft | "directories_empty", string>>>({});
  const [pathFocus, setPathFocus] = useState<number | null>(null);

  function setField<K extends keyof LibraryDraft>(key: K, val: LibraryDraft[K]) {
    setDraft(d => ({ ...d, [key]: val }));
    setErrors(e => ({ ...e, [key]: undefined }));
  }

  function setDir(i: number, val: string) {
    setDraft(d => {
      const dirs = [...d.directories];
      dirs[i] = val;
      return { ...d, directories: dirs };
    });
    setErrors(e => ({ ...e, directories_empty: undefined }));
  }

  function addDir() { setDraft(d => ({ ...d, directories: [...d.directories, ""] })); }

  function removeDir(i: number) {
    setDraft(d => ({ ...d, directories: d.directories.filter((_, j) => j !== i) }));
  }

  function validate() {
    const e: typeof errors = {};
    if (!draft.display_name.trim()) e.display_name = "Name is required.";
    const filled = draft.directories.filter(p => p.trim());
    if (!filled.length) e.directories_empty = "At least one directory path is required.";
    return e;
  }

  function submit() {
    const e = validate();
    if (Object.keys(e).length) { setErrors(e); return; }
    onAdd({ ...draft, directories: draft.directories.filter(p => p.trim()) });
    onClose();
  }

  // Close on backdrop click
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center"
      style={{ background: "rgba(0,0,0,0.6)" }}
      onClick={e => { if (e.target === e.currentTarget) onClose(); }}>
      <div className="flex flex-col border"
        style={{ background: C.panel, borderColor: C.border, borderRadius: 6, width: 520, maxHeight: "88vh", boxShadow: "0 24px 64px rgba(0,0,0,0.55)" }}>

        {/* Header */}
        <div className="flex items-center justify-between px-5 py-4 border-b flex-shrink-0"
          style={{ borderColor: C.border }}>
          <div>
            <h2 className="text-[14px] font-semibold" style={{ color: C.fg }}>Add Library</h2>
            <p className="text-[11px] mt-0.5" style={{ color: C.muted }}>POST /v1/libraries</p>
          </div>
          <button onClick={onClose}
            className="w-7 h-7 flex items-center justify-center transition-opacity hover:opacity-70"
            style={{ color: C.muted }}>
            <Svg d={P.x} size={15} sw={2} />
          </button>
        </div>

        {/* Body */}
        <div className="flex-1 overflow-y-auto px-5 py-5 space-y-5">

          {/* Display name */}
          <div>
            <label className="block text-[11px] font-semibold uppercase mb-1.5"
              style={{ color: C.muted, letterSpacing: "0.07em" }}>
              Name <span style={{ color: "#E05252" }}>*</span>
            </label>
            <input
              autoFocus
              type="text"
              value={draft.display_name}
              onChange={e => setField("display_name", e.target.value)}
              placeholder="e.g. Movies"
              className="w-full text-[13px] px-3 py-2 border outline-none"
              style={{
                background: C.surface, color: C.fg,
                borderColor: errors.display_name ? "#E05252" : draft.display_name ? C.blue : C.border,
                borderRadius: 4,
              }} />
            {errors.display_name && (
              <p className="text-[11px] mt-1" style={{ color: "#E05252" }}>{errors.display_name}</p>
            )}
          </div>

          {/* Content type */}
          <div>
            <label className="block text-[11px] font-semibold uppercase mb-1.5"
              style={{ color: C.muted, letterSpacing: "0.07em" }}>
              Content type <span style={{ color: "#E05252" }}>*</span>
              <span className="normal-case font-normal ml-2" style={{ color: C.muted, letterSpacing: 0 }}>— immutable after creation</span>
            </label>
            <div className="flex gap-2">
              {(["MOVIES", "TV_SHOWS"] as const).map(t => (
                <button key={t} onClick={() => setField("content_type", t)}
                  className="flex-1 py-2 text-[12px] font-semibold border transition-colors"
                  style={{
                    borderRadius: 4,
                    background: draft.content_type === t ? C.blueBg : C.surface,
                    borderColor: draft.content_type === t ? C.blue : C.border,
                    color: draft.content_type === t ? C.blue : C.muted,
                  }}>
                  {t === "MOVIES" ? "Movies" : "TV Shows"}
                </button>
              ))}
            </div>
          </div>

          {/* Directories */}
          <div>
            <label className="block text-[11px] font-semibold uppercase mb-1.5"
              style={{ color: C.muted, letterSpacing: "0.07em" }}>
              Directories <span style={{ color: "#E05252" }}>*</span>
            </label>
            <div className="space-y-2">
              {draft.directories.map((dir, i) => (
                <div key={i} className="flex items-center gap-2">
                  <div className="flex-1 flex items-center border"
                    style={{
                      borderRadius: 4,
                      borderColor: pathFocus === i ? C.blue : dir.trim() ? C.border : errors.directories_empty ? "#E05252" : C.border,
                      background: C.surface,
                    }}>
                    <span className="px-2.5 flex-shrink-0" style={{ color: C.muted }}>
                      <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">
                        <path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z" />
                      </svg>
                    </span>
                    <input
                      type="text"
                      value={dir}
                      onChange={e => setDir(i, e.target.value)}
                      onFocus={() => setPathFocus(i)}
                      onBlur={() => setPathFocus(null)}
                      placeholder="/media/movies"
                      className="flex-1 text-[12px] font-mono py-2 pr-2 bg-transparent outline-none"
                      style={{ color: C.fg }} />
                  </div>
                  {draft.directories.length > 1 && (
                    <button onClick={() => removeDir(i)}
                      className="flex-shrink-0 w-7 h-7 flex items-center justify-center transition-opacity hover:opacity-70"
                      style={{ color: C.muted }}>
                      <Svg d={P.x} size={13} sw={2} />
                    </button>
                  )}
                </div>
              ))}
              {errors.directories_empty && (
                <p className="text-[11px]" style={{ color: "#E05252" }}>{errors.directories_empty}</p>
              )}
            </div>
            <button onClick={addDir}
              className="mt-2 flex items-center gap-1.5 text-[12px] font-medium transition-opacity hover:opacity-70"
              style={{ color: C.blue }}>
              <Svg d={P.plus} size={12} sw={2.2} /> Add path
            </button>
          </div>

          {/* Advanced — collapsible */}
          <AdvancedLibraryOptions draft={draft} setField={setField} />

        </div>

        {/* Footer */}
        <div className="flex items-center justify-end gap-2 px-5 py-4 border-t flex-shrink-0"
          style={{ borderColor: C.border }}>
          <button onClick={onClose}
            className="text-[12px] font-medium px-4 py-1.5 border transition-colors hover:opacity-80"
            style={{ color: C.muted, borderColor: C.border, borderRadius: 4 }}>
            Cancel
          </button>
          <button onClick={submit}
            className="text-[12px] font-medium px-4 py-1.5 text-white transition-opacity hover:opacity-90"
            style={{ background: C.blue, borderRadius: 4 }}>
            Create library
          </button>
        </div>
      </div>
    </div>
  );
}

function AdvancedLibraryOptions({
  draft, setField,
}: {
  draft: LibraryDraft;
  setField: <K extends keyof LibraryDraft>(key: K, val: LibraryDraft[K]) => void;
}) {
  const [open, setOpen] = useState(false);
  return (
    <div>
      <button onClick={() => setOpen(v => !v)}
        className="flex items-center gap-1.5 text-[11px] font-semibold uppercase transition-opacity hover:opacity-70"
        style={{ color: C.muted, letterSpacing: "0.07em" }}>
        <svg width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5"
          strokeLinecap="round" strokeLinejoin="round"
          style={{ transform: open ? "rotate(90deg)" : "rotate(0deg)", transition: "transform 0.15s" }}>
          <path d="M9 18l6-6-6-6" />
        </svg>
        Advanced options
      </button>
      {open && (
        <div className="mt-4 space-y-4 pl-1">
          {/* Enabled */}
          <div className="flex items-center justify-between">
            <div>
              <p className="text-[12px] font-medium" style={{ color: C.fg }}>Enabled</p>
              <p className="text-[11px] mt-0.5" style={{ color: C.muted }}>Uncheck to create the library without triggering an immediate scan.</p>
            </div>
            <button onClick={() => setField("enabled", !draft.enabled)} className="flex-shrink-0">
              <TogglePill on={draft.enabled} />
            </button>
          </div>
          {/* Metadata language */}
          <div>
            <label className="block text-[11px] font-semibold uppercase mb-1.5"
              style={{ color: C.muted, letterSpacing: "0.07em" }}>
              Metadata language override
            </label>
            <input
              type="text"
              value={draft.metadata_language}
              onChange={e => setField("metadata_language", e.target.value)}
              placeholder="Inherit from server (e.g. en)"
              className="text-[12px] px-3 py-2 border outline-none"
              style={{
                background: C.surface, color: C.fg,
                borderColor: draft.metadata_language ? C.blue : C.border,
                borderRadius: 4, width: 240,
              }} />
            <p className="text-[11px] mt-1" style={{ color: C.muted }}>BCP-47 code. Leave empty to inherit the server default.</p>
          </div>
          {/* Custom ID */}
          <div>
            <label className="block text-[11px] font-semibold uppercase mb-1.5"
              style={{ color: C.muted, letterSpacing: "0.07em" }}>
              Custom ID <span className="normal-case font-normal" style={{ letterSpacing: 0 }}>— optional, for reproducible config</span>
            </label>
            <input
              type="text"
              value={draft.id}
              onChange={e => setField("id", e.target.value)}
              placeholder="e.g. lib_movies (server-assigned if blank)"
              className="text-[12px] font-mono px-3 py-2 border outline-none"
              style={{
                background: C.surface, color: C.fg,
                borderColor: draft.id ? C.blue : C.border,
                borderRadius: 4, width: 300,
              }} />
          </div>
        </div>
      )}
    </div>
  );
}

// ─── Libraries view ───────────────────────────────────────────────────────────
function LibrariesView() {
  const [libraries, setLibraries] = useState(LIBRARIES);
  const [showAdd, setShowAdd] = useState(false);

  function addLibrary(draft: LibraryDraft) {
    const newLib = {
      id: draft.id || `lib_${Date.now()}`,
      name: draft.display_name,
      type: draft.content_type,
      paths: draft.directories,
      items: 0,
      size: "—",
      scanState: "IDLE" as const,
      lastScan: "never",
    };
    setLibraries(ls => [...ls, newLib]);
  }

  const totalTB = "12.5 TB"; // would be recalculated from live data

  return (
    <div className="flex-1 flex flex-col min-h-0" style={{ background: C.surface }}>
      {showAdd && <AddLibraryModal onClose={() => setShowAdd(false)} onAdd={addLibrary} />}

      <div className="flex items-center justify-between px-5 py-3 flex-shrink-0 border-b" style={{ borderColor: C.border, background: C.card }}>
        <div>
          <h1 className="text-[14px] font-semibold" style={{ color: C.fg }}>Libraries</h1>
          <p className="text-[11px] mt-0.5" style={{ color: C.muted }}>{libraries.length} {libraries.length === 1 ? "library" : "libraries"} · {totalTB} total</p>
        </div>
        <button onClick={() => setShowAdd(true)}
          className="flex items-center gap-1.5 text-[12px] font-medium px-3 py-1.5 text-white transition-opacity hover:opacity-90"
          style={{ background: C.blue, borderRadius: 4 }}>
          <Svg d={P.plus} size={13} sw={2} /> Add Library
        </button>
      </div>
      <div className="flex-1 overflow-auto">
        <table className="w-full border-collapse">
          <thead className="sticky top-0 z-10">
            <tr>
              {["Name", "Type", "Paths", "Items", "Size", "Scan State", "Last Scan", ""].map(h => <Th key={h} ch={h} />)}
            </tr>
          </thead>
          <tbody>
            {libraries.map((lib) => (
              <tr key={lib.id} className="hover:bg-[#212D42] transition-colors"
                style={{ background: C.card, height: 52, borderBottom: `1px solid ${C.border}`, cursor: "default" }}>
                <Td ch={<span className="text-[13px] font-medium" style={{ color: C.fg }}>{lib.name}</span>} />
                <Td ch={<span className="text-[11px] font-semibold px-1.5 py-0.5" style={{ background: C.faint, color: C.muted, borderRadius: 2 }}>{lib.type}</span>} />
                <Td ch={
                  <div className="space-y-0.5">
                    {lib.paths.map(p => <p key={p} className="text-[11px] font-mono" style={{ color: C.muted }}>{p}</p>)}
                  </div>
                } />
                <Td ch={<span className="text-[12px] tabular-nums" style={{ color: C.fg }}>{lib.items.toLocaleString()}</span>} mono />
                <Td ch={<span className="text-[12px] tabular-nums" style={{ color: C.muted }}>{lib.size}</span>} mono />
                <Td ch={<StateTag state={lib.scanState} />} />
                <Td ch={<span className="text-[12px]" style={{ color: C.muted }}>{lib.lastScan}</span>} />
                <Td cls="pr-4" ch={
                  <button className="text-[11px] font-medium px-2 py-1 border hover:border-[#6366F1] hover:text-[#6366F1] transition-colors"
                    style={{ color: C.muted, borderColor: C.border, borderRadius: 2 }}>
                    Scan
                  </button>
                } />
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

// ─── Search data ──────────────────────────────────────────────────────────────
const SEARCH_PEOPLE = [
  { id: "p_01", name: "Bryan Cranston",  role: "Actor",    known: "Breaking Bad, Malcolm in the Middle", poster: "https://images.unsplash.com/photo-1507003211169-0a1dd7228f2d?w=120&h=120&fit=crop&auto=format" },
  { id: "p_02", name: "Cate Blanchett",  role: "Actress",  known: "Poor Things, Tár, Notes on a Scandal", poster: "https://images.unsplash.com/photo-1544005313-94ddf0286df2?w=120&h=120&fit=crop&auto=format" },
  { id: "p_03", name: "Denis Villeneuve",role: "Director", known: "Dune, Arrival, Blade Runner 2049", poster: "https://images.unsplash.com/photo-1500648767791-00dcc994a43e?w=120&h=120&fit=crop&auto=format" },
];

const SEARCH_EPISODES = [
  { id: "ep_01", show: "Breaking Bad",  title: "Ozymandias",   season: 5, ep: 14, duration: "47m", synopsis: "Walt faces the consequences of his choices as everything collapses.", still: "https://images.unsplash.com/photo-1594908900066-3f47337549d8?w=320&h=180&fit=crop&auto=format", watched: true },
  { id: "ep_02", show: "Slow Horses",   title: "Fly Paper",    season: 4, ep: 2,  duration: "51m", synopsis: "Lamb and the team race to prevent a catastrophic intelligence breach.", still: "https://images.unsplash.com/photo-1513759565286-20e9c5fad06b?w=320&h=180&fit=crop&auto=format", watched: false },
  { id: "ep_03", show: "The Bear",      title: "Forks",        season: 1, ep: 7,  duration: "27m", synopsis: "Carmy implements a radical change in kitchen structure.", still: "https://images.unsplash.com/photo-1414235077428-338989a2e8c0?w=320&h=180&fit=crop&auto=format", watched: true },
];

type SearchType = "All" | "Movies" | "TV Shows" | "Episodes" | "People";

const RECENT_SEARCHES = ["Breaking Bad", "Dune", "Denis Villeneuve", "Cate Blanchett"];

function highlight(text: string, q: string) {
  if (!q.trim()) return <>{text}</>;
  const idx = text.toLowerCase().indexOf(q.toLowerCase());
  if (idx === -1) return <>{text}</>;
  return (
    <>
      {text.slice(0, idx)}
      <mark style={{ background: C.blueBg, color: C.blue, borderRadius: 1 }}>{text.slice(idx, idx + q.length)}</mark>
      {text.slice(idx + q.length)}
    </>
  );
}

function SearchView() {
  const [q, setQ] = useState("");
  const [type, setType] = useState<SearchType>("All");
  const { play } = React.useContext(PlayerContext);

  const trimmed = q.trim().toLowerCase();

  const filteredMovies  = MOVIES.filter(m =>
    m.title.toLowerCase().includes(trimmed) || String(m.year).includes(trimmed) || m.codec.toLowerCase().includes(trimmed)
  );
  const filteredShows   = TV_SHOWS.filter(s =>
    s.title.toLowerCase().includes(trimmed) || s.networks.toLowerCase().includes(trimmed)
  );
  const filteredEps     = SEARCH_EPISODES.filter(e =>
    e.title.toLowerCase().includes(trimmed) || e.show.toLowerCase().includes(trimmed)
  );
  const filteredPeople  = SEARCH_PEOPLE.filter(p =>
    p.name.toLowerCase().includes(trimmed) || p.known.toLowerCase().includes(trimmed)
  );

  const totalResults = filteredMovies.length + filteredShows.length + filteredEps.length + filteredPeople.length;

  const types: { id: SearchType; count?: number }[] = [
    { id: "All",      count: trimmed ? totalResults : undefined },
    { id: "Movies",   count: trimmed ? filteredMovies.length : undefined },
    { id: "TV Shows", count: trimmed ? filteredShows.length : undefined },
    { id: "Episodes", count: trimmed ? filteredEps.length : undefined },
    { id: "People",   count: trimmed ? filteredPeople.length : undefined },
  ];

  const showMovies  = trimmed && (type === "All" || type === "Movies")  && filteredMovies.length > 0;
  const showShows   = trimmed && (type === "All" || type === "TV Shows") && filteredShows.length > 0;
  const showEps     = trimmed && (type === "All" || type === "Episodes") && filteredEps.length > 0;
  const showPeople  = trimmed && (type === "All" || type === "People")   && filteredPeople.length > 0;
  const hasResults  = showMovies || showShows || showEps || showPeople;

  return (
    <div className="flex-1 flex flex-col min-h-0" style={{ background: C.surface }}>

      {/* Search bar + type tabs */}
      <div className="px-5 pt-4 pb-0 border-b flex-shrink-0" style={{ borderColor: C.border, background: C.card }}>
        <div className="flex items-center gap-2 px-3 py-2 border"
          style={{ border: `1px solid ${trimmed ? C.blue : C.border}`, borderRadius: 4, maxWidth: 600, background: C.surface }}>
          <span style={{ color: trimmed ? C.blue : C.muted }}><Svg d={P.search} size={14} /></span>
          <input
            autoFocus
            type="text"
            value={q}
            onChange={e => { setQ(e.target.value); setType("All"); }}
            onKeyDown={e => { if (e.key === "Escape") setQ(""); }}
            placeholder="Search movies, shows, episodes, people…"
            className="flex-1 bg-transparent outline-none text-[13px] min-w-0"
            style={{ color: C.fg }} />
          {q && (
            <button onClick={() => setQ("")}
              className="flex-shrink-0 transition-opacity hover:opacity-70"
              style={{ color: C.muted }}>
              <Svg d={P.x} size={13} sw={2} />
            </button>
          )}
        </div>

        {/* Type filter tabs */}
        <div className="flex items-center gap-0 mt-3 -mb-px">
          {types.map(({ id, count }) => {
            const active = type === id;
            const zero = count === 0;
            return (
              <button key={id} onClick={() => !zero && setType(id)}
                className="flex items-center gap-1.5 text-[12px] font-medium px-3 py-2 border-b-2 transition-colors"
                style={{
                  borderColor: active ? C.blue : "transparent",
                  color: active ? C.blue : zero ? C.faint : C.muted,
                  cursor: zero ? "default" : "pointer",
                }}>
                {id}
                {count !== undefined && (
                  <span className="text-[10px] tabular-nums px-1 py-px rounded"
                    style={{ background: active ? C.blueBg : C.faint, color: active ? C.blue : zero ? C.faint : C.muted }}>
                    {count}
                  </span>
                )}
              </button>
            );
          })}
        </div>
      </div>

      {/* Results body */}
      <div className="flex-1 overflow-y-auto">

        {/* Empty / idle state */}
        {!trimmed && (
          <div className="px-5 py-6 space-y-6">
            {/* Recent searches */}
            <div>
              <h2 className="text-[10px] font-semibold uppercase tracking-widest mb-3" style={{ color: C.muted }}>Recent searches</h2>
              <div className="flex flex-wrap gap-2">
                {RECENT_SEARCHES.map(r => (
                  <button key={r} onClick={() => setQ(r)}
                    className="flex items-center gap-2 text-[12px] px-3 py-1.5 border transition-colors hover:border-[#6366F1] hover:text-[#6366F1]"
                    style={{ color: C.muted, borderColor: C.border, borderRadius: 4, background: C.card }}>
                    <Svg d={P.search} size={12} />
                    {r}
                  </button>
                ))}
              </div>
            </div>

            {/* Browse suggestions */}
            <div>
              <h2 className="text-[10px] font-semibold uppercase tracking-widest mb-3" style={{ color: C.muted }}>Recently added</h2>
              <div className="flex gap-3 overflow-x-auto pb-1">
                {MOVIES.slice(0, 7).map(m => (
                  <PosterCard key={m.id} title={m.title} year={m.year} resolution={m.resolution}
                    status={m.status} played={m.played} pct={m.pct} poster={m.poster}
                    onPlay={() => play(movieToNowPlaying(m))} />
                ))}
              </div>
            </div>
          </div>
        )}

        {/* No results */}
        {trimmed && !hasResults && (
          <div className="flex flex-col items-center justify-center h-48 gap-2">
            <Svg d={P.search} size={22} sw={1.4} />
            <p className="text-[13px] font-medium" style={{ color: C.fg }}>No results for "{q}"</p>
            <p className="text-[12px]" style={{ color: C.muted }}>Try a different title, person, or keyword.</p>
          </div>
        )}

        {/* Results sections */}
        {hasResults && (
          <div className="px-5 py-5 space-y-8">

            {/* Movies */}
            {showMovies && (
              <section>
                <h2 className="text-[10px] font-semibold uppercase tracking-widest mb-3" style={{ color: C.muted }}>
                  Movies <span className="ml-1 tabular-nums" style={{ color: C.faint }}>·  {filteredMovies.length}</span>
                </h2>
                <div className="border overflow-hidden" style={{ border: `1px solid ${C.border}`, borderRadius: 4 }}>
                  {filteredMovies.map((m, i) => (
                    <div key={m.id}
                      className="flex items-center gap-3 px-3 py-2.5 group cursor-pointer transition-colors"
                      style={{ borderTop: i > 0 ? `1px solid ${C.border}` : "none", background: C.card }}
                      onMouseEnter={e => (e.currentTarget.style.background = C.cardHover)}
                      onMouseLeave={e => (e.currentTarget.style.background = C.card)}
                      onClick={() => play(movieToNowPlaying(m))}>
                      {/* Thumb */}
                      <div className="flex-shrink-0 overflow-hidden" style={{ width: 36, height: 54, borderRadius: 2, background: C.surface }}>
                        <img src={m.poster} alt={m.title} className="w-full h-full object-cover" />
                      </div>
                      {/* Info */}
                      <div className="flex-1 min-w-0">
                        <p className="text-[13px] font-medium truncate" style={{ color: C.fg }}>{highlight(m.title, q)}</p>
                        <div className="flex items-center gap-2 mt-0.5">
                          <span className="text-[11px]" style={{ color: C.muted }}>{m.year}</span>
                          <span className="text-[10px] font-semibold px-1 py-px" style={{ background: C.faint, color: C.muted, borderRadius: 2 }}>{m.resolution}</span>
                          <span className="text-[10px]" style={{ color: C.muted }}>{m.runtime}</span>
                        </div>
                      </div>
                      {/* Status + size */}
                      <div className="flex items-center gap-3 flex-shrink-0">
                        <StateTag state={m.status} />
                        <span className="text-[11px] tabular-nums" style={{ color: C.muted }}>{fmt(m.sizeMb)}</span>
                        <div className="w-6 h-6 rounded-full flex items-center justify-center opacity-0 group-hover:opacity-100 transition-opacity"
                          style={{ background: C.blue }}>
                          <SvgFill d={P.play} size={10} />
                        </div>
                      </div>
                    </div>
                  ))}
                </div>
              </section>
            )}

            {/* TV Shows */}
            {showShows && (
              <section>
                <h2 className="text-[10px] font-semibold uppercase tracking-widest mb-3" style={{ color: C.muted }}>
                  TV Shows <span className="ml-1 tabular-nums" style={{ color: C.faint }}>·  {filteredShows.length}</span>
                </h2>
                <div className="border overflow-hidden" style={{ border: `1px solid ${C.border}`, borderRadius: 4 }}>
                  {filteredShows.map((s, i) => (
                    <div key={s.id}
                      className="flex items-center gap-3 px-3 py-2.5 group cursor-pointer transition-colors"
                      style={{ borderTop: i > 0 ? `1px solid ${C.border}` : "none", background: C.card }}
                      onMouseEnter={e => (e.currentTarget.style.background = C.cardHover)}
                      onMouseLeave={e => (e.currentTarget.style.background = C.card)}>
                      {/* Thumb */}
                      <div className="flex-shrink-0 overflow-hidden" style={{ width: 36, height: 54, borderRadius: 2, background: C.surface }}>
                        <img src={s.poster} alt={s.title} className="w-full h-full object-cover" />
                      </div>
                      {/* Info */}
                      <div className="flex-1 min-w-0">
                        <p className="text-[13px] font-medium truncate" style={{ color: C.fg }}>{highlight(s.title, q)}</p>
                        <div className="flex items-center gap-2 mt-0.5">
                          <span className="text-[11px]" style={{ color: C.muted }}>{s.years}</span>
                          <span className="text-[11px]" style={{ color: C.muted }}>{highlight(s.networks, q)}</span>
                          <span className="text-[10px] font-semibold px-1 py-px" style={{ background: C.faint, color: C.muted, borderRadius: 2 }}>
                            {s.episodes} eps
                          </span>
                        </div>
                      </div>
                      {/* Unwatched + status */}
                      <div className="flex items-center gap-3 flex-shrink-0">
                        {s.unwatched > 0 && (
                          <span className="text-[11px] font-semibold px-1.5 py-0.5" style={{ background: C.blueBg, color: C.blue, borderRadius: 2 }}>
                            {s.unwatched} new
                          </span>
                        )}
                        <StateTag state={s.status} />
                      </div>
                    </div>
                  ))}
                </div>
              </section>
            )}

            {/* Episodes */}
            {showEps && (
              <section>
                <h2 className="text-[10px] font-semibold uppercase tracking-widest mb-3" style={{ color: C.muted }}>
                  Episodes <span className="ml-1 tabular-nums" style={{ color: C.faint }}>·  {filteredEps.length}</span>
                </h2>
                <div className="grid gap-3" style={{ gridTemplateColumns: "repeat(auto-fill, minmax(300px, 1fr))" }}>
                  {filteredEps.map(ep => (
                    <div key={ep.id} className="border overflow-hidden group cursor-pointer transition-colors"
                      style={{ borderRadius: 4, border: `1px solid ${C.border}`, background: C.card }}
                      onMouseEnter={e => (e.currentTarget.style.borderColor = C.blue)}
                      onMouseLeave={e => (e.currentTarget.style.borderColor = C.border)}>
                      {/* Still */}
                      <div className="relative overflow-hidden" style={{ aspectRatio: "16/9", background: C.surface }}>
                        <img src={ep.still} alt={ep.title} className="w-full h-full object-cover transition-transform duration-200 group-hover:scale-[1.03]" />
                        <div className="absolute inset-0" style={{ background: "linear-gradient(to top, rgba(11,14,21,0.7) 0%, transparent 50%)" }} />
                        {ep.watched && (
                          <div className="absolute top-2 left-2">
                            <span className="text-[9px] font-semibold uppercase px-1.5 py-0.5" style={{ background: C.faint, color: C.muted, borderRadius: 2 }}>Watched</span>
                          </div>
                        )}
                        <div className="absolute bottom-0 left-0 right-0 p-2.5">
                          <p className="text-[12px] font-semibold" style={{ color: C.fg }}>{highlight(ep.title, q)}</p>
                        </div>
                        <div className="absolute inset-0 flex items-center justify-center opacity-0 group-hover:opacity-100 transition-opacity">
                          <div className="w-9 h-9 rounded-full flex items-center justify-center"
                            style={{ background: "rgba(79,132,232,0.85)" }}>
                            <SvgFill d={P.play} size={12} />
                          </div>
                        </div>
                      </div>
                      {/* Meta */}
                      <div className="px-3 py-2.5">
                        <div className="flex items-center gap-1.5 mb-1">
                          <span className="text-[11px] font-medium" style={{ color: C.blue }}>{highlight(ep.show, q)}</span>
                          <span style={{ color: C.faint }}>·</span>
                          <span className="text-[10px] font-semibold" style={{ color: C.muted }}>S{String(ep.season).padStart(2,"0")}E{String(ep.ep).padStart(2,"0")}</span>
                          <span style={{ color: C.faint }}>·</span>
                          <span className="text-[10px]" style={{ color: C.muted }}>{ep.duration}</span>
                        </div>
                        <p className="text-[11px] leading-snug line-clamp-2" style={{ color: C.muted }}>{ep.synopsis}</p>
                      </div>
                    </div>
                  ))}
                </div>
              </section>
            )}

            {/* People */}
            {showPeople && (
              <section>
                <h2 className="text-[10px] font-semibold uppercase tracking-widest mb-3" style={{ color: C.muted }}>
                  People <span className="ml-1 tabular-nums" style={{ color: C.faint }}>·  {filteredPeople.length}</span>
                </h2>
                <div className="flex gap-3 flex-wrap">
                  {filteredPeople.map(p => (
                    <div key={p.id} className="border cursor-pointer transition-colors group"
                      style={{ borderRadius: 4, border: `1px solid ${C.border}`, background: C.card, width: 160 }}
                      onMouseEnter={e => (e.currentTarget.style.borderColor = C.blue)}
                      onMouseLeave={e => (e.currentTarget.style.borderColor = C.border)}>
                      <div className="overflow-hidden" style={{ aspectRatio: "1/1", borderRadius: "4px 4px 0 0", background: C.surface }}>
                        <img src={p.poster} alt={p.name} className="w-full h-full object-cover transition-transform duration-200 group-hover:scale-[1.04]" />
                      </div>
                      <div className="px-3 py-2.5">
                        <p className="text-[12px] font-semibold truncate" style={{ color: C.fg }}>{highlight(p.name, q)}</p>
                        <p className="text-[10px] font-semibold uppercase mt-0.5" style={{ color: C.blue, letterSpacing: "0.05em" }}>{p.role}</p>
                        <p className="text-[10px] mt-1 leading-snug line-clamp-2" style={{ color: C.muted }}>{p.known}</p>
                      </div>
                    </div>
                  ))}
                </div>
              </section>
            )}

          </div>
        )}
      </div>
    </div>
  );
}

// ─── Storage Locations ─────────────────────────────────────────────────────────
interface StorageLocation {
  id: string;
  display_name: string;
  path: string;
  enabled: boolean;
  is_default: boolean;
  state: "OK" | "DEGRADED" | "UNREACHABLE";
  reserved_bytes: number;
  capacity_bytes: number;
  available_bytes: number;
  used_bytes: number;
  pending_bytes: number;
  effective_available_bytes: number;
  rendition_count: number;
  create_time: string;
}

const STORAGE_LOCATIONS: StorageLocation[] = [
  {
    id: "sl_primary",
    display_name: "Primary NAS",
    path: "/mnt/nas/mediaserver/renditions",
    enabled: true,
    is_default: true,
    state: "OK",
    reserved_bytes: 107_374_182_400,       // 100 GB reserved
    capacity_bytes: 10_995_116_277_760,    // 10 TB
    available_bytes: 3_848_290_697_216,    // 3.58 TB free
    used_bytes: 7_146_825_580_544,         // 6.49 TB used
    pending_bytes: 42_949_672_960,         // 40 GB in-flight
    effective_available_bytes: 3_698_460_026_880,
    rendition_count: 4812,
    create_time: "2026-01-08T11:00:00Z",
  },
  {
    id: "sl_overflow",
    display_name: "Overflow SSD",
    path: "/mnt/ssd/overflow",
    enabled: true,
    is_default: false,
    state: "OK",
    reserved_bytes: 21_474_836_480,        // 20 GB reserved
    capacity_bytes: 1_999_844_352,         // ~1.86 TB (1.86 TB SSD)
    available_bytes: 859_832_180_736,      // ~800 GB free
    used_bytes: 1_140_012_171_264,
    pending_bytes: 5_368_709_120,          // 5 GB in-flight
    effective_available_bytes: 832_988_831_744,
    rendition_count: 1103,
    create_time: "2026-03-15T09:30:00Z",
  },
  {
    id: "sl_archive",
    display_name: "Archive Drive",
    path: "/mnt/archive/cold",
    enabled: false,
    is_default: false,
    state: "UNREACHABLE",
    reserved_bytes: 0,
    capacity_bytes: 21_990_232_555_520,    // 20 TB
    available_bytes: 0,
    used_bytes: 0,
    pending_bytes: 0,
    effective_available_bytes: 0,
    rendition_count: 2201,
    create_time: "2025-11-02T14:20:00Z",
  },
];

function fmtBytes(b: number): string {
  if (b >= 1e12) return `${(b / 1e12).toFixed(2)} TB`;
  if (b >= 1e9)  return `${(b / 1e9).toFixed(1)} GB`;
  if (b >= 1e6)  return `${(b / 1e6).toFixed(0)} MB`;
  return `${b} B`;
}

function CapacityBar({ loc }: { loc: StorageLocation }) {
  const usedPct  = loc.capacity_bytes > 0 ? (loc.used_bytes  / loc.capacity_bytes) * 100 : 0;
  const pendPct  = loc.capacity_bytes > 0 ? (loc.pending_bytes / loc.capacity_bytes) * 100 : 0;
  const resvPct  = loc.capacity_bytes > 0 ? (loc.reserved_bytes / loc.capacity_bytes) * 100 : 0;
  const warn     = usedPct + pendPct > 85;
  const barColor = loc.state === "UNREACHABLE" ? C.muted
                 : warn ? C.warn
                 : C.blue;
  return (
    <div className="space-y-1">
      <div className="relative h-1.5 w-full rounded-full overflow-hidden" style={{ background: C.faint }}>
        {/* used */}
        <div className="absolute left-0 top-0 h-full" style={{ width: `${Math.min(usedPct, 100)}%`, background: barColor }} />
        {/* pending */}
        <div className="absolute top-0 h-full" style={{ left: `${Math.min(usedPct, 100)}%`, width: `${Math.min(pendPct, 100 - usedPct)}%`, background: C.warn, opacity: 0.6 }} />
        {/* reserved marker */}
        {resvPct > 0 && (
          <div className="absolute top-0 h-full w-px" style={{ left: `${Math.min(100 - resvPct, 99)}%`, background: C.muted, opacity: 0.5 }} />
        )}
      </div>
      <div className="flex items-center justify-between">
        <div className="flex items-center gap-3 text-[11px] tabular-nums" style={{ color: C.muted }}>
          <span><span style={{ color: barColor }}>{fmtBytes(loc.used_bytes)}</span> used</span>
          {loc.pending_bytes > 0 && <span style={{ color: C.warn }}>{fmtBytes(loc.pending_bytes)} pending</span>}
          {loc.reserved_bytes > 0 && <span>{fmtBytes(loc.reserved_bytes)} reserved</span>}
        </div>
        <span className="text-[11px] tabular-nums" style={{ color: warn ? C.warn : C.muted }}>
          {fmtBytes(loc.effective_available_bytes)} effective free
        </span>
      </div>
    </div>
  );
}

function StorageStateTag({ state }: { state: StorageLocation["state"] }) {
  const cfg = {
    OK:          { label: "OK",          bg: C.successBg, color: C.success },
    DEGRADED:    { label: "DEGRADED",    bg: C.warnBg,    color: C.warn    },
    UNREACHABLE: { label: "UNREACHABLE", bg: C.dangerBg,  color: C.danger  },
  }[state];
  return (
    <span className="text-[10px] font-semibold uppercase px-1.5 py-0.5"
      style={{ background: cfg.bg, color: cfg.color, borderRadius: 2, letterSpacing: "0.05em" }}>
      {cfg.label}
    </span>
  );
}

// ─── Add Location modal ───────────────────────────────────────────────────────
interface LocationDraft {
  display_name: string;
  path: string;
  enabled: boolean;
  is_default: boolean;
  reserved_gb: string;
}

const EMPTY_LOCATION_DRAFT: LocationDraft = {
  display_name: "",
  path: "",
  enabled: true,
  is_default: false,
  reserved_gb: "",
};

function AddLocationModal({ onClose, onAdd }: { onClose: () => void; onAdd: (draft: LocationDraft) => void }) {
  const [draft, setDraft] = useState<LocationDraft>({ ...EMPTY_LOCATION_DRAFT });
  const [errors, setErrors] = useState<Partial<Record<keyof LocationDraft, string>>>({});
  const [pathFocus, setPathFocus] = useState(false);
  const [advanced, setAdvanced] = useState(false);

  function setField<K extends keyof LocationDraft>(key: K, val: LocationDraft[K]) {
    setDraft(d => ({ ...d, [key]: val }));
    setErrors(e => ({ ...e, [key]: undefined }));
  }

  function validate() {
    const e: typeof errors = {};
    if (!draft.display_name.trim()) e.display_name = "Name is required.";
    if (!draft.path.trim()) e.path = "Mount path is required.";
    else if (!draft.path.startsWith("/")) e.path = "Path must be absolute (start with /).";
    if (draft.reserved_gb && (isNaN(Number(draft.reserved_gb)) || Number(draft.reserved_gb) < 0))
      e.reserved_gb = "Must be a non-negative number.";
    return e;
  }

  function submit() {
    const e = validate();
    if (Object.keys(e).length) { setErrors(e); return; }
    onAdd(draft);
    onClose();
  }

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center"
      style={{ background: "rgba(0,0,0,0.6)" }}
      onClick={e => { if (e.target === e.currentTarget) onClose(); }}>
      <div className="flex flex-col border"
        style={{ background: C.panel, borderColor: C.border, borderRadius: 6, width: 520, maxHeight: "88vh", boxShadow: "0 24px 64px rgba(0,0,0,0.55)" }}>

        {/* Header */}
        <div className="flex items-center justify-between px-5 py-4 border-b flex-shrink-0"
          style={{ borderColor: C.border }}>
          <div>
            <h2 className="text-[14px] font-semibold" style={{ color: C.fg }}>Add Storage Location</h2>
            <p className="text-[11px] mt-0.5" style={{ color: C.muted }}>POST /v1/storageLocations</p>
          </div>
          <button onClick={onClose}
            className="w-7 h-7 flex items-center justify-center transition-opacity hover:opacity-70"
            style={{ color: C.muted }}>
            <Svg d={P.x} size={15} sw={2} />
          </button>
        </div>

        {/* Body */}
        <div className="flex-1 overflow-y-auto px-5 py-5 space-y-5">

          {/* Display name */}
          <div>
            <label className="block text-[11px] font-semibold uppercase mb-1.5"
              style={{ color: C.muted, letterSpacing: "0.07em" }}>
              Name <span style={{ color: C.danger }}>*</span>
            </label>
            <input
              autoFocus
              type="text"
              value={draft.display_name}
              onChange={e => setField("display_name", e.target.value)}
              placeholder="e.g. Primary NAS"
              className="w-full text-[13px] px-3 py-2 border outline-none"
              style={{
                background: C.surface, color: C.fg,
                borderColor: errors.display_name ? C.danger : draft.display_name ? C.blue : C.border,
                borderRadius: 4,
              }} />
            {errors.display_name && (
              <p className="text-[11px] mt-1" style={{ color: C.danger }}>{errors.display_name}</p>
            )}
          </div>

          {/* Mount path */}
          <div>
            <label className="block text-[11px] font-semibold uppercase mb-1.5"
              style={{ color: C.muted, letterSpacing: "0.07em" }}>
              Mount path <span style={{ color: C.danger }}>*</span>
            </label>
            <div className="flex items-center border"
              style={{
                borderRadius: 4,
                borderColor: errors.path ? C.danger : pathFocus ? C.blue : draft.path ? C.border : C.border,
                background: C.surface,
              }}>
              <span className="px-2.5 flex-shrink-0" style={{ color: C.muted }}>
                <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">
                  <path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z" />
                </svg>
              </span>
              <input
                type="text"
                value={draft.path}
                onChange={e => setField("path", e.target.value)}
                onFocus={() => setPathFocus(true)}
                onBlur={() => setPathFocus(false)}
                placeholder="/mnt/nas/mediaserver/renditions"
                className="flex-1 text-[12px] font-mono py-2 pr-3 bg-transparent outline-none"
                style={{ color: C.fg }} />
            </div>
            {errors.path
              ? <p className="text-[11px] mt-1" style={{ color: C.danger }}>{errors.path}</p>
              : <p className="text-[11px] mt-1" style={{ color: C.muted }}>Absolute filesystem path where renditions will be stored.</p>
            }
          </div>

          {/* Set as default */}
          <div className="flex items-center justify-between py-0.5">
            <div>
              <p className="text-[12px] font-medium" style={{ color: C.fg }}>Set as default</p>
              <p className="text-[11px] mt-0.5" style={{ color: C.muted }}>New renditions are written here when no location is specified.</p>
            </div>
            <button onClick={() => setField("is_default", !draft.is_default)} className="flex-shrink-0">
              <TogglePill on={draft.is_default} />
            </button>
          </div>

          {/* Advanced — collapsible */}
          <div>
            <button onClick={() => setAdvanced(v => !v)}
              className="flex items-center gap-1.5 text-[11px] font-semibold uppercase transition-opacity hover:opacity-70"
              style={{ color: C.muted, letterSpacing: "0.07em" }}>
              <svg width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5"
                strokeLinecap="round" strokeLinejoin="round"
                style={{ transform: advanced ? "rotate(90deg)" : "rotate(0deg)", transition: "transform 0.15s" }}>
                <path d="M9 18l6-6-6-6" />
              </svg>
              Advanced options
            </button>
            {advanced && (
              <div className="mt-4 space-y-4 pl-1">
                {/* Enabled toggle */}
                <div className="flex items-center justify-between">
                  <div>
                    <p className="text-[12px] font-medium" style={{ color: C.fg }}>Enabled</p>
                    <p className="text-[11px] mt-0.5" style={{ color: C.muted }}>Uncheck to register the location without making it available for writes.</p>
                  </div>
                  <button onClick={() => setField("enabled", !draft.enabled)} className="flex-shrink-0">
                    <TogglePill on={draft.enabled} />
                  </button>
                </div>

                {/* Reserved space */}
                <div>
                  <label className="block text-[11px] font-semibold uppercase mb-1.5"
                    style={{ color: C.muted, letterSpacing: "0.07em" }}>
                    Reserved space (GB)
                  </label>
                  <input
                    type="text"
                    inputMode="decimal"
                    value={draft.reserved_gb}
                    onChange={e => setField("reserved_gb", e.target.value)}
                    placeholder="0"
                    className="text-[12px] px-3 py-2 border outline-none"
                    style={{
                      background: C.surface, color: C.fg,
                      borderColor: errors.reserved_gb ? C.danger : draft.reserved_gb ? C.blue : C.border,
                      borderRadius: 4, width: 160,
                    }} />
                  {errors.reserved_gb
                    ? <p className="text-[11px] mt-1" style={{ color: C.danger }}>{errors.reserved_gb}</p>
                    : <p className="text-[11px] mt-1" style={{ color: C.muted }}>Capacity held back from allocation. Leave empty for no reservation.</p>
                  }
                </div>
              </div>
            )}
          </div>

        </div>

        {/* Footer */}
        <div className="flex items-center justify-end gap-2 px-5 py-4 border-t flex-shrink-0"
          style={{ borderColor: C.border }}>
          <button onClick={onClose}
            className="text-[12px] font-medium px-4 py-1.5 border transition-colors hover:opacity-80"
            style={{ color: C.muted, borderColor: C.border, borderRadius: 4 }}>
            Cancel
          </button>
          <button onClick={submit}
            className="text-[12px] font-medium px-4 py-1.5 text-white transition-opacity hover:opacity-90"
            style={{ background: C.blue, borderRadius: 4 }}>
            Add location
          </button>
        </div>
      </div>
    </div>
  );
}

function StorageLocationsView() {
  const [locations, setLocations] = useState(STORAGE_LOCATIONS);
  const [selectedId, setSelectedId] = useState<string>(STORAGE_LOCATIONS[0].id);
  const [showAdd, setShowAdd] = useState(false);

  function addLocation(draft: LocationDraft) {
    const reserved = draft.reserved_gb ? Math.round(Number(draft.reserved_gb) * 1_073_741_824) : 0;
    const newLoc: StorageLocation = {
      id: `sl_${Date.now()}`,
      display_name: draft.display_name,
      path: draft.path,
      enabled: draft.enabled,
      is_default: draft.is_default,
      state: "OK",
      reserved_bytes: reserved,
      capacity_bytes: 0,
      available_bytes: 0,
      used_bytes: 0,
      pending_bytes: 0,
      effective_available_bytes: 0,
      rendition_count: 0,
      create_time: new Date().toISOString(),
    };
    if (draft.is_default) {
      setLocations(ls => ls.map(l => ({ ...l, is_default: false })).concat(newLoc));
    } else {
      setLocations(ls => [...ls, newLoc]);
    }
    setSelectedId(newLoc.id);
  }
  const selected = locations.find(l => l.id === selectedId) ?? locations[0];
  const totalCapacity = locations.filter(l => l.state !== "UNREACHABLE").reduce((s, l) => s + l.capacity_bytes, 0);
  const totalUsed     = locations.filter(l => l.state !== "UNREACHABLE").reduce((s, l) => s + l.used_bytes, 0);
  const totalPending  = locations.filter(l => l.state !== "UNREACHABLE").reduce((s, l) => s + l.pending_bytes, 0);
  const totalRenditions = locations.reduce((s, l) => s + l.rendition_count, 0);

  return (
    <div className="flex-1 flex flex-col min-h-0" style={{ background: C.surface }}>
      {showAdd && <AddLocationModal onClose={() => setShowAdd(false)} onAdd={addLocation} />}
      {/* Topbar */}
      <div className="flex items-center justify-between px-5 py-3 flex-shrink-0 border-b" style={{ borderColor: C.border, background: C.card }}>
        <div>
          <h1 className="text-[14px] font-semibold" style={{ color: C.fg }}>Storage Locations</h1>
          <p className="text-[11px] mt-0.5" style={{ color: C.muted }}>
            {fmtBytes(totalUsed)} used of {fmtBytes(totalCapacity)} across {locations.filter(l => l.state !== "UNREACHABLE").length} reachable locations · {totalRenditions.toLocaleString()} renditions
          </p>
        </div>
        <button onClick={() => setShowAdd(true)}
          className="flex items-center gap-1.5 text-[12px] font-medium px-3 py-1.5 text-white transition-opacity hover:opacity-90"
          style={{ background: C.blue, borderRadius: 4 }}>
          <Svg d={P.plus} size={13} sw={2} /> Add Location
        </button>
      </div>

      {/* Aggregate capacity bar */}
      <div className="px-5 py-3 border-b flex-shrink-0" style={{ borderColor: C.border, background: C.card }}>
        <div className="flex items-center gap-4 mb-2">
          <span className="text-[10px] font-semibold uppercase" style={{ color: C.muted, letterSpacing: "0.07em" }}>Aggregate capacity (reachable)</span>
          <span className="text-[11px] tabular-nums ml-auto" style={{ color: C.muted }}>
            {((totalUsed + totalPending) / totalCapacity * 100).toFixed(1)}% used
          </span>
        </div>
        <div className="relative h-2 w-full rounded-full overflow-hidden" style={{ background: C.faint }}>
          <div className="absolute left-0 top-0 h-full rounded-full" style={{ width: `${(totalUsed / totalCapacity) * 100}%`, background: C.blue }} />
          <div className="absolute top-0 h-full rounded-full" style={{
            left: `${(totalUsed / totalCapacity) * 100}%`,
            width: `${(totalPending / totalCapacity) * 100}%`,
            background: C.warn, opacity: 0.65,
          }} />
        </div>
        <div className="flex items-center gap-5 mt-1.5 text-[11px]" style={{ color: C.muted }}>
          <span className="flex items-center gap-1.5">
            <span className="inline-block w-2 h-2 rounded-sm" style={{ background: C.blue }} />
            {fmtBytes(totalUsed)} used
          </span>
          <span className="flex items-center gap-1.5">
            <span className="inline-block w-2 h-2 rounded-sm" style={{ background: C.warn, opacity: 0.65 }} />
            {fmtBytes(totalPending)} pending
          </span>
          <span className="flex items-center gap-1.5">
            <span className="inline-block w-2 h-2 rounded-sm" style={{ background: C.faint }} />
            {fmtBytes(totalCapacity - totalUsed - totalPending)} free
          </span>
        </div>
      </div>

      {/* Body: list + detail */}
      <div className="flex-1 flex min-h-0 overflow-hidden">
        {/* Location list */}
        <div className="flex flex-col flex-shrink-0 border-r overflow-y-auto" style={{ width: 280, borderColor: C.border }}>
          {locations.map(loc => {
            const isSelected = loc.id === selectedId;
            const usedPct = loc.capacity_bytes > 0 ? (loc.used_bytes / loc.capacity_bytes) * 100 : 0;
            const barColor = loc.state === "UNREACHABLE" ? C.muted : usedPct > 85 ? C.warn : C.blue;
            return (
              <button key={loc.id} onClick={() => setSelectedId(loc.id)}
                className="w-full text-left px-3 py-3 border-b transition-colors"
                style={{
                  borderColor: C.border,
                  background: isSelected ? C.blueBg : "transparent",
                  borderLeft: isSelected ? `2px solid ${C.blue}` : "2px solid transparent",
                  cursor: "pointer",
                }}>
                <div className="flex items-center justify-between mb-1">
                  <span className="text-[12px] font-medium truncate mr-2" style={{ color: isSelected ? C.blue : C.fg }}>{loc.display_name}</span>
                  <div className="flex items-center gap-1.5 flex-shrink-0">
                    {loc.is_default && (
                      <span className="text-[9px] font-semibold uppercase px-1 py-px" style={{ background: C.blueBg, color: C.blue, borderRadius: 2 }}>DEFAULT</span>
                    )}
                    <StorageStateTag state={loc.state} />
                  </div>
                </div>
                <p className="text-[10px] font-mono truncate mb-2" style={{ color: C.muted }}>{loc.path}</p>
                <div className="relative h-1 w-full rounded-full overflow-hidden" style={{ background: C.faint }}>
                  <div className="absolute left-0 top-0 h-full" style={{ width: `${Math.min(usedPct, 100)}%`, background: barColor }} />
                </div>
                <div className="flex items-center justify-between mt-1">
                  <span className="text-[10px] tabular-nums" style={{ color: C.muted }}>{fmtBytes(loc.used_bytes)} / {fmtBytes(loc.capacity_bytes)}</span>
                  <span className="text-[10px] tabular-nums" style={{ color: C.muted }}>{loc.rendition_count.toLocaleString()} renditions</span>
                </div>
              </button>
            );
          })}
        </div>

        {/* Detail panel */}
        <div className="flex-1 flex flex-col min-h-0 overflow-y-auto">
          {/* Detail header */}
          <div className="flex items-start justify-between px-5 py-4 flex-shrink-0 border-b" style={{ borderColor: C.border, background: C.card }}>
            <div>
              <div className="flex items-center gap-2 mb-1">
                <StorageStateTag state={selected.state} />
                {selected.is_default && (
                  <span className="text-[10px] font-semibold uppercase px-1.5 py-0.5" style={{ background: C.blueBg, color: C.blue, borderRadius: 2, letterSpacing: "0.06em" }}>DEFAULT</span>
                )}
                {!selected.enabled && (
                  <span className="text-[10px] font-semibold uppercase px-1.5 py-0.5" style={{ background: C.faint, color: C.muted, borderRadius: 2 }}>DISABLED</span>
                )}
              </div>
              <h1 className="text-[16px] font-semibold" style={{ color: C.fg }}>{selected.display_name}</h1>
              <p className="text-[11px] font-mono mt-0.5" style={{ color: C.muted }}>{selected.path}</p>
            </div>
            <div className="flex items-center gap-2 flex-shrink-0 mt-1">
              {!selected.is_default && selected.state === "OK" && (
                <button className="text-[12px] font-medium px-3 py-1.5 border transition-colors" style={{ color: C.muted, borderColor: C.border, borderRadius: 4 }}>Set Default</button>
              )}
              <button className="text-[12px] font-medium px-3 py-1.5 border transition-colors" style={{ color: C.muted, borderColor: C.border, borderRadius: 4 }}>Edit</button>
              <button className="text-[12px] font-medium px-3 py-1.5 border transition-colors hover:border-[#E05252] hover:text-[#E05252]" style={{ color: C.muted, borderColor: C.border, borderRadius: 4 }}>Delete</button>
            </div>
          </div>

          <div className="px-5 py-5 space-y-6">
            {/* Capacity detail */}
            <section>
              <h2 className="text-[11px] font-semibold uppercase mb-3" style={{ color: C.muted, letterSpacing: "0.07em" }}>Capacity</h2>
              <div className="p-4 border space-y-4" style={{ background: C.card, borderColor: C.border, borderRadius: 4 }}>
                <CapacityBar loc={selected} />
                <div className="grid grid-cols-4 gap-x-6 gap-y-4 pt-2 border-t" style={{ borderColor: C.border }}>
                  {[
                    { label: "Total",     value: fmtBytes(selected.capacity_bytes),            color: C.fg   },
                    { label: "Used",      value: fmtBytes(selected.used_bytes),                color: C.blue },
                    { label: "Pending",   value: fmtBytes(selected.pending_bytes),             color: selected.pending_bytes > 0 ? C.warn : C.muted },
                    { label: "Reserved",  value: fmtBytes(selected.reserved_bytes),            color: C.muted },
                    { label: "Available", value: fmtBytes(selected.available_bytes),           color: C.fg   },
                    { label: "Eff. Free", value: fmtBytes(selected.effective_available_bytes), color: C.success },
                    { label: "Renditions",value: selected.rendition_count.toLocaleString(),    color: C.fg   },
                  ].map(({ label, value, color }) => (
                    <div key={label} className="flex flex-col gap-0.5">
                      <span className="text-[10px] font-semibold uppercase" style={{ color: C.muted, letterSpacing: "0.07em" }}>{label}</span>
                      <span className="text-[13px] font-semibold tabular-nums" style={{ color }}>{value}</span>
                    </div>
                  ))}
                </div>
              </div>
            </section>

            {/* Configuration */}
            <section>
              <h2 className="text-[11px] font-semibold uppercase mb-3" style={{ color: C.muted, letterSpacing: "0.07em" }}>Configuration</h2>
              <div className="grid grid-cols-2 gap-4">
                {/* Enabled toggle */}
                <div className="flex items-center justify-between p-4 border" style={{ background: C.card, borderColor: C.border, borderRadius: 4 }}>
                  <div>
                    <p className="text-[13px] font-medium" style={{ color: C.fg }}>Enabled</p>
                    <p className="text-[11px] mt-0.5" style={{ color: C.muted }}>Allow new renditions to be placed here</p>
                  </div>
                  <TogglePill on={selected.enabled} />
                </div>
                {/* Default toggle */}
                <div className="flex items-center justify-between p-4 border" style={{ background: C.card, borderColor: C.border, borderRadius: 4 }}>
                  <div>
                    <p className="text-[13px] font-medium" style={{ color: C.fg }}>Default location</p>
                    <p className="text-[11px] mt-0.5" style={{ color: C.muted }}>Preferred when placement is unspecified</p>
                  </div>
                  <TogglePill on={selected.is_default} />
                </div>
                {/* Reserved bytes */}
                <div className="p-4 border" style={{ background: C.card, borderColor: C.border, borderRadius: 4 }}>
                  <p className="text-[10px] font-semibold uppercase mb-1" style={{ color: C.muted, letterSpacing: "0.07em" }}>Reserved Space</p>
                  <p className="text-[20px] font-semibold tabular-nums" style={{ color: C.fg }}>{fmtBytes(selected.reserved_bytes)}</p>
                  <p className="text-[11px] mt-0.5" style={{ color: C.muted }}>Kept free; subtracted from effective available</p>
                </div>
                {/* Path */}
                <div className="p-4 border" style={{ background: C.card, borderColor: C.border, borderRadius: 4 }}>
                  <p className="text-[10px] font-semibold uppercase mb-1" style={{ color: C.muted, letterSpacing: "0.07em" }}>Path</p>
                  <p className="text-[12px] font-mono break-all" style={{ color: C.fg }}>{selected.path}</p>
                </div>
              </div>
            </section>

            {/* Placement eligibility note */}
            <section>
              <div className="flex items-start gap-3 p-4 border" style={{
                background: selected.state === "OK" && selected.enabled ? C.successBg : C.dangerBg,
                borderColor: selected.state === "OK" && selected.enabled ? "rgba(52,201,122,0.2)" : "rgba(224,82,82,0.2)",
                borderRadius: 4,
              }}>
                <div className="w-1.5 h-1.5 rounded-full mt-1.5 flex-shrink-0" style={{ background: selected.state === "OK" && selected.enabled ? C.success : C.danger }} />
                <div>
                  <p className="text-[12px] font-semibold" style={{ color: selected.state === "OK" && selected.enabled ? C.success : C.danger }}>
                    {selected.state === "OK" && selected.enabled ? "Placement eligible" : "Not placement eligible"}
                  </p>
                  <p className="text-[11px] mt-0.5" style={{ color: C.muted }}>
                    {selected.state === "UNREACHABLE"
                      ? "Location is unreachable. Existing renditions remain servable but no new work will be scheduled here."
                      : selected.state === "DEGRADED"
                      ? "Location is reachable but reporting errors. Placement is suspended until the state returns to OK."
                      : !selected.enabled
                      ? "Location is disabled. Enable it to allow the scheduler to place new renditions here."
                      : "State is OK and enabled. The scheduler will consider this location for new rendition placement."}
                  </p>
                </div>
              </div>
            </section>

            {/* Metadata */}
            <section>
              <h2 className="text-[11px] font-semibold uppercase mb-3" style={{ color: C.muted, letterSpacing: "0.07em" }}>Metadata</h2>
              <div className="grid grid-cols-3 gap-4">
                {[
                  { label: "ID",      value: selected.id,                                         mono: true  },
                  { label: "Created", value: new Date(selected.create_time).toLocaleDateString(), mono: false },
                ].map(({ label, value, mono }) => (
                  <div key={label} className="flex flex-col gap-0.5 p-4 border" style={{ background: C.card, borderColor: C.border, borderRadius: 4 }}>
                    <span className="text-[10px] font-semibold uppercase" style={{ color: C.muted, letterSpacing: "0.07em" }}>{label}</span>
                    <span className={`text-[12px] ${mono ? "font-mono" : "font-medium"} break-all`} style={{ color: C.fg }}>{value}</span>
                  </div>
                ))}
              </div>
            </section>
          </div>
        </div>
      </div>
    </div>
  );
}

function PlaceholderView({ label }: { label: string }) {
  return (
    <div className="flex-1 flex items-center justify-center" style={{ background: C.surface }}>
      <p className="text-[13px]" style={{ color: C.muted }}>{label}</p>
    </div>
  );
}

// ─── Users ────────────────────────────────────────────────────────────────────
type Role = "OWNER" | "ADMIN" | "MEMBER" | "GUEST";
type Permission = "LIBRARY_READ" | "TRANSCODE_MANAGE" | "MEDIA_DELETE" | "METADATA_EDIT" | "SERVER_MANAGE";

interface AppUser {
  id: string;
  username: string;
  display_name: string;
  email: string;
  role: Role;
  permissions: Permission[];
  permission_overrides: string[];
  library_ids: string[];   // empty = all
  enabled: boolean;
  active_session_count: number;
  max_concurrent_streams: number;  // 0 = inherit, -1 = unlimited
  last_sign_in_time: string | null;
  create_time: string;
  // preferences
  preferred_audio_language: string;
  preferred_subtitle_language: string;
  subtitles_enabled: boolean;
  auto_play_next: boolean;
  max_streaming_bitrate_bps: number;  // 0 = unlimited
  // avatar color (for generated avatar)
  avatarColor: string;
}

const ROLE_DEFAULTS: Record<Role, Permission[]> = {
  OWNER:  ["LIBRARY_READ", "TRANSCODE_MANAGE", "MEDIA_DELETE", "METADATA_EDIT", "SERVER_MANAGE"],
  ADMIN:  ["LIBRARY_READ", "TRANSCODE_MANAGE", "MEDIA_DELETE", "METADATA_EDIT", "SERVER_MANAGE"],
  MEMBER: ["LIBRARY_READ", "TRANSCODE_MANAGE"],
  GUEST:  ["LIBRARY_READ"],
};

const ALL_PERMISSIONS: { id: Permission; label: string; description: string }[] = [
  { id: "LIBRARY_READ",     label: "Library Read",     description: "Browse and play media" },
  { id: "TRANSCODE_MANAGE", label: "Transcode Manage", description: "Create and manage transcode jobs" },
  { id: "MEDIA_DELETE",     label: "Media Delete",     description: "Delete items from libraries" },
  { id: "METADATA_EDIT",    label: "Metadata Edit",    description: "Edit titles, artwork, and metadata" },
  { id: "SERVER_MANAGE",    label: "Server Manage",    description: "Full admin: settings, users, workers" },
];

const USERS_DATA: AppUser[] = [
  {
    id: "u_k91xa2",
    username: "aaron",
    display_name: "Aaron Chen",
    email: "aaron@example.com",
    role: "OWNER",
    permissions: ["LIBRARY_READ", "TRANSCODE_MANAGE", "MEDIA_DELETE", "METADATA_EDIT", "SERVER_MANAGE"],
    permission_overrides: [],
    library_ids: [],
    enabled: true,
    active_session_count: 1,
    max_concurrent_streams: -1,
    last_sign_in_time: "2026-09-10T08:12:00Z",
    create_time: "2026-01-08T11:00:00Z",
    preferred_audio_language: "en",
    preferred_subtitle_language: "en",
    subtitles_enabled: false,
    auto_play_next: true,
    max_streaming_bitrate_bps: 0,
    avatarColor: "#6366F1",
  },
  {
    id: "u_m2bx7p",
    username: "maya",
    display_name: "Maya Patel",
    email: "maya@example.com",
    role: "ADMIN",
    permissions: ["LIBRARY_READ", "TRANSCODE_MANAGE", "MEDIA_DELETE", "METADATA_EDIT", "SERVER_MANAGE"],
    permission_overrides: [],
    library_ids: [],
    enabled: true,
    active_session_count: 0,
    max_concurrent_streams: 0,
    last_sign_in_time: "2026-09-09T20:44:00Z",
    create_time: "2026-01-10T14:30:00Z",
    preferred_audio_language: "en",
    preferred_subtitle_language: "",
    subtitles_enabled: false,
    auto_play_next: true,
    max_streaming_bitrate_bps: 0,
    avatarColor: "#34C97A",
  },
  {
    id: "u_r5qw3n",
    username: "riley",
    display_name: "Riley Kim",
    email: "riley@example.com",
    role: "MEMBER",
    permissions: ["LIBRARY_READ", "TRANSCODE_MANAGE"],
    permission_overrides: ["+METADATA_EDIT"],
    library_ids: [],
    enabled: true,
    active_session_count: 2,
    max_concurrent_streams: 0,
    last_sign_in_time: "2026-09-10T11:03:00Z",
    create_time: "2026-02-14T09:15:00Z",
    preferred_audio_language: "ko",
    preferred_subtitle_language: "en",
    subtitles_enabled: true,
    auto_play_next: true,
    max_streaming_bitrate_bps: 20_000_000,
    avatarColor: "#E8A23A",
  },
  {
    id: "u_t8hy6c",
    username: "tomasz",
    display_name: "Tomasz Wiśniewski",
    email: "tomasz@example.com",
    role: "MEMBER",
    permissions: ["LIBRARY_READ", "TRANSCODE_MANAGE"],
    permission_overrides: [],
    library_ids: ["lib_movies"],
    enabled: true,
    active_session_count: 0,
    max_concurrent_streams: 2,
    last_sign_in_time: "2026-09-07T17:29:00Z",
    create_time: "2026-03-01T16:00:00Z",
    preferred_audio_language: "pl",
    preferred_subtitle_language: "pl",
    subtitles_enabled: true,
    auto_play_next: false,
    max_streaming_bitrate_bps: 0,
    avatarColor: "#A78BFA",
  },
  {
    id: "u_j2lq9f",
    username: "jamie_g",
    display_name: "Jamie Goldstein",
    email: "jamie@example.com",
    role: "GUEST",
    permissions: ["LIBRARY_READ"],
    permission_overrides: [],
    library_ids: ["lib_movies", "lib_tv"],
    enabled: true,
    active_session_count: 1,
    max_concurrent_streams: 1,
    last_sign_in_time: "2026-09-10T09:55:00Z",
    create_time: "2026-05-20T10:00:00Z",
    preferred_audio_language: "en",
    preferred_subtitle_language: "",
    subtitles_enabled: false,
    auto_play_next: false,
    max_streaming_bitrate_bps: 8_000_000,
    avatarColor: "#F472B6",
  },
  {
    id: "u_d4np1s",
    username: "dev_scanner",
    display_name: "Scanner Bot",
    email: "",
    role: "MEMBER",
    permissions: ["LIBRARY_READ", "TRANSCODE_MANAGE"],
    permission_overrides: ["-TRANSCODE_MANAGE"],
    library_ids: [],
    enabled: false,
    active_session_count: 0,
    max_concurrent_streams: 0,
    last_sign_in_time: null,
    create_time: "2026-06-11T08:00:00Z",
    preferred_audio_language: "en",
    preferred_subtitle_language: "",
    subtitles_enabled: false,
    auto_play_next: false,
    max_streaming_bitrate_bps: 0,
    avatarColor: "#64748B",
  },
];

const ROLE_CONFIG: Record<Role, { color: string; bg: string; label: string }> = {
  OWNER:  { color: "#E8A23A", bg: "rgba(232,162,58,0.12)",  label: "Owner"  },
  ADMIN:  { color: "#6366F1", bg: "rgba(99,102,241,0.14)",  label: "Admin"  },
  MEMBER: { color: C.fg,      bg: C.faint,                  label: "Member" },
  GUEST:  { color: C.muted,   bg: C.faint,                  label: "Guest"  },
};

function RoleBadge({ role }: { role: Role }) {
  const cfg = ROLE_CONFIG[role];
  return (
    <span className="text-[10px] font-semibold uppercase px-1.5 py-0.5"
      style={{ background: cfg.bg, color: cfg.color, borderRadius: 2, letterSpacing: "0.06em" }}>
      {cfg.label}
    </span>
  );
}

function PermissionPip({ granted, override }: { granted: boolean; override?: "added" | "removed" }) {
  return (
    <div className="w-1.5 h-1.5 rounded-full"
      style={{ background: override === "added" ? C.success : override === "removed" ? C.danger : granted ? C.blue : C.faint }} />
  );
}

// ─── Invite User modal ────────────────────────────────────────────────────────
const AVATAR_COLORS = ["#6366F1", "#34C97A", "#E8A23A", "#E05252", "#8B5CF6", "#06B6D4", "#F43F5E", "#10B981"];

interface InviteDraft {
  display_name: string;
  username: string;
  email: string;
  role: Role;
  send_email: boolean;
}

const EMPTY_INVITE: InviteDraft = {
  display_name: "",
  username: "",
  email: "",
  role: "MEMBER",
  send_email: true,
};

function InviteUserModal({ onClose, onAdd }: { onClose: () => void; onAdd: (draft: InviteDraft) => void }) {
  const [draft, setDraft] = useState<InviteDraft>({ ...EMPTY_INVITE });
  const [errors, setErrors] = useState<Partial<Record<keyof InviteDraft, string>>>({});

  function setField<K extends keyof InviteDraft>(key: K, val: InviteDraft[K]) {
    setDraft(d => ({ ...d, [key]: val }));
    setErrors(e => ({ ...e, [key]: undefined }));
  }

  function validate() {
    const e: typeof errors = {};
    if (!draft.display_name.trim()) e.display_name = "Display name is required.";
    if (!draft.username.trim()) e.username = "Username is required.";
    else if (!/^[a-z0-9_.-]+$/.test(draft.username)) e.username = "Only lowercase letters, numbers, _, ., and - allowed.";
    if (draft.email && !/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(draft.email)) e.email = "Enter a valid email address.";
    return e;
  }

  function submit() {
    const e = validate();
    if (Object.keys(e).length) { setErrors(e); return; }
    onAdd(draft);
    onClose();
  }

  const roleDescriptions: Record<Role, string> = {
    OWNER:  "Full control — cannot be assigned via invite.",
    ADMIN:  "Manage libraries, users, and server settings.",
    MEMBER: "Browse, play, and request transcodes.",
    GUEST:  "Read-only library access.",
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center"
      style={{ background: "rgba(0,0,0,0.6)" }}
      onClick={e => { if (e.target === e.currentTarget) onClose(); }}>
      <div className="flex flex-col border"
        style={{ background: C.panel, borderColor: C.border, borderRadius: 6, width: 480, maxHeight: "88vh", boxShadow: "0 24px 64px rgba(0,0,0,0.55)" }}>

        {/* Header */}
        <div className="flex items-center justify-between px-5 py-4 border-b flex-shrink-0"
          style={{ borderColor: C.border }}>
          <div>
            <h2 className="text-[14px] font-semibold" style={{ color: C.fg }}>Invite User</h2>
            <p className="text-[11px] mt-0.5" style={{ color: C.muted }}>POST /v1/users</p>
          </div>
          <button onClick={onClose}
            className="w-7 h-7 flex items-center justify-center transition-opacity hover:opacity-70"
            style={{ color: C.muted }}>
            <Svg d={P.x} size={15} sw={2} />
          </button>
        </div>

        {/* Body */}
        <div className="flex-1 overflow-y-auto px-5 py-5 space-y-5">

          {/* Display name */}
          <div>
            <label className="block text-[11px] font-semibold uppercase mb-1.5"
              style={{ color: C.muted, letterSpacing: "0.07em" }}>
              Display name <span style={{ color: C.danger }}>*</span>
            </label>
            <input
              autoFocus
              type="text"
              value={draft.display_name}
              onChange={e => setField("display_name", e.target.value)}
              placeholder="e.g. Jane Smith"
              className="w-full text-[13px] px-3 py-2 border outline-none"
              style={{
                background: C.surface, color: C.fg,
                borderColor: errors.display_name ? C.danger : draft.display_name ? C.blue : C.border,
                borderRadius: 4,
              }} />
            {errors.display_name && (
              <p className="text-[11px] mt-1" style={{ color: C.danger }}>{errors.display_name}</p>
            )}
          </div>

          {/* Username + Email side by side */}
          <div className="grid gap-3" style={{ gridTemplateColumns: "1fr 1fr" }}>
            <div>
              <label className="block text-[11px] font-semibold uppercase mb-1.5"
                style={{ color: C.muted, letterSpacing: "0.07em" }}>
                Username <span style={{ color: C.danger }}>*</span>
              </label>
              <div className="flex items-center border"
                style={{
                  borderRadius: 4,
                  borderColor: errors.username ? C.danger : draft.username ? C.blue : C.border,
                  background: C.surface,
                }}>
                <span className="pl-2.5 text-[13px] flex-shrink-0" style={{ color: C.muted }}>@</span>
                <input
                  type="text"
                  value={draft.username}
                  onChange={e => setField("username", e.target.value.toLowerCase())}
                  placeholder="jsmith"
                  className="flex-1 text-[13px] py-2 pr-3 pl-1 bg-transparent outline-none"
                  style={{ color: C.fg }} />
              </div>
              {errors.username && (
                <p className="text-[11px] mt-1" style={{ color: C.danger }}>{errors.username}</p>
              )}
            </div>
            <div>
              <label className="block text-[11px] font-semibold uppercase mb-1.5"
                style={{ color: C.muted, letterSpacing: "0.07em" }}>
                Email
              </label>
              <input
                type="email"
                value={draft.email}
                onChange={e => setField("email", e.target.value)}
                placeholder="jane@example.com"
                className="w-full text-[13px] px-3 py-2 border outline-none"
                style={{
                  background: C.surface, color: C.fg,
                  borderColor: errors.email ? C.danger : draft.email ? C.blue : C.border,
                  borderRadius: 4,
                }} />
              {errors.email && (
                <p className="text-[11px] mt-1" style={{ color: C.danger }}>{errors.email}</p>
              )}
            </div>
          </div>

          {/* Role */}
          <div>
            <label className="block text-[11px] font-semibold uppercase mb-1.5"
              style={{ color: C.muted, letterSpacing: "0.07em" }}>
              Role <span style={{ color: C.danger }}>*</span>
            </label>
            <div className="grid gap-2" style={{ gridTemplateColumns: "1fr 1fr 1fr" }}>
              {(["ADMIN", "MEMBER", "GUEST"] as Role[]).map(r => {
                const cfg = ROLE_CONFIG[r];
                const active = draft.role === r;
                return (
                  <button key={r} onClick={() => setField("role", r)}
                    className="flex flex-col items-start px-3 py-2.5 border transition-colors text-left"
                    style={{
                      borderRadius: 4,
                      background: active ? cfg.bg : C.surface,
                      borderColor: active ? cfg.color : C.border,
                    }}>
                    <span className="text-[11px] font-semibold" style={{ color: active ? cfg.color : C.fg }}>{r}</span>
                    <span className="text-[10px] mt-0.5 leading-snug" style={{ color: C.muted }}>{roleDescriptions[r]}</span>
                  </button>
                );
              })}
            </div>
          </div>

          {/* Send invite email */}
          <div className="flex items-center justify-between py-0.5">
            <div>
              <p className="text-[12px] font-medium" style={{ color: C.fg }}>Send invite email</p>
              <p className="text-[11px] mt-0.5" style={{ color: C.muted }}>
                {draft.email ? `An invite link will be sent to ${draft.email}.` : "Add an email address to send an invite link."}
              </p>
            </div>
            <button onClick={() => setField("send_email", !draft.send_email)}
              disabled={!draft.email}
              className="flex-shrink-0 transition-opacity"
              style={{ opacity: draft.email ? 1 : 0.35 }}>
              <TogglePill on={draft.send_email && !!draft.email} />
            </button>
          </div>

        </div>

        {/* Footer */}
        <div className="flex items-center justify-end gap-2 px-5 py-4 border-t flex-shrink-0"
          style={{ borderColor: C.border }}>
          <button onClick={onClose}
            className="text-[12px] font-medium px-4 py-1.5 border transition-colors hover:opacity-80"
            style={{ color: C.muted, borderColor: C.border, borderRadius: 4 }}>
            Cancel
          </button>
          <button onClick={submit}
            className="text-[12px] font-medium px-4 py-1.5 text-white transition-opacity hover:opacity-90"
            style={{ background: C.blue, borderRadius: 4 }}>
            Create user
          </button>
        </div>
      </div>
    </div>
  );
}

function UsersView() {
  const [users, setUsers] = useState(USERS_DATA);
  const [selectedId, setSelectedId] = useState<string>(USERS_DATA[0].id);
  const [tab, setTab] = useState<"overview" | "permissions" | "preferences">("overview");
  const [showInvite, setShowInvite] = useState(false);
  const user = users.find(u => u.id === selectedId) ?? users[0];

  const activeCount  = users.filter(u => u.enabled).length;
  const streamCount  = users.reduce((s, u) => s + u.active_session_count, 0);

  function addUser(draft: InviteDraft) {
    const newUser: AppUser = {
      id: `usr_${Date.now()}`,
      username: draft.username,
      display_name: draft.display_name,
      email: draft.email,
      role: draft.role,
      permissions: ROLE_DEFAULTS[draft.role],
      permission_overrides: [],
      library_ids: [],
      enabled: true,
      active_session_count: 0,
      max_concurrent_streams: 0,
      last_sign_in_time: null,
      create_time: new Date().toISOString(),
      preferred_audio_language: "",
      preferred_subtitle_language: "",
      subtitles_enabled: false,
      auto_play_next: true,
      max_streaming_bitrate_bps: 0,
      avatarColor: AVATAR_COLORS[users.length % AVATAR_COLORS.length],
    };
    setUsers(us => [...us, newUser]);
    setSelectedId(newUser.id);
  }

  function initials(u: AppUser) {
    return u.display_name.split(" ").map(p => p[0]).join("").slice(0, 2).toUpperCase();
  }

  function relTime(iso: string | null) {
    if (!iso) return "Never";
    const diff = Date.now() - new Date(iso).getTime();
    const mins = Math.floor(diff / 60000);
    if (mins < 2)   return "Just now";
    if (mins < 60)  return `${mins}m ago`;
    const hrs = Math.floor(mins / 60);
    if (hrs < 24)   return `${hrs}h ago`;
    return `${Math.floor(hrs / 24)}d ago`;
  }

  function streamsLabel(n: number) {
    if (n === -1) return "Unlimited";
    if (n === 0)  return "Server default";
    return `${n} max`;
  }

  return (
    <div className="flex-1 flex flex-col min-h-0" style={{ background: C.surface }}>
      {showInvite && <InviteUserModal onClose={() => setShowInvite(false)} onAdd={addUser} />}
      {/* Topbar */}
      <div className="flex items-center justify-between px-5 py-3 flex-shrink-0 border-b"
        style={{ borderColor: C.border, background: C.card }}>
        <div>
          <h1 className="text-[14px] font-semibold" style={{ color: C.fg }}>Users</h1>
          <p className="text-[11px] mt-0.5" style={{ color: C.muted }}>
            {activeCount} active · {users.length - activeCount} disabled · {streamCount} active stream{streamCount !== 1 ? "s" : ""}
          </p>
        </div>
        <button onClick={() => setShowInvite(true)}
          className="flex items-center gap-1.5 text-[12px] font-medium px-3 py-1.5 text-white transition-opacity hover:opacity-90"
          style={{ background: C.blue, borderRadius: 4 }}>
          <Svg d={P.plus} size={13} sw={2} /> Invite User
        </button>
      </div>

      {/* Body */}
      <div className="flex-1 flex min-h-0 overflow-hidden">

        {/* User list */}
        <div className="flex flex-col flex-shrink-0 border-r overflow-y-auto" style={{ width: 268, borderColor: C.border }}>
          {users.map(u => {
            const isSelected = u.id === selectedId;
            return (
              <button key={u.id} onClick={() => { setSelectedId(u.id); setTab("overview"); }}
                className="w-full text-left px-3 py-2.5 border-b transition-colors flex items-center gap-2.5"
                style={{
                  borderColor: C.border,
                  background: isSelected ? C.blueBg : "transparent",
                  borderLeft: isSelected ? `2px solid ${C.blue}` : "2px solid transparent",
                  cursor: "pointer",
                  opacity: u.enabled ? 1 : 0.5,
                }}>
                {/* Avatar */}
                <div className="flex-shrink-0 w-7 h-7 rounded-full flex items-center justify-center text-[10px] font-bold"
                  style={{ background: u.avatarColor, color: "#fff" }}>
                  {initials(u)}
                </div>
                <div className="flex-1 min-w-0">
                  <div className="flex items-center gap-1.5 mb-0.5">
                    <span className="text-[12px] font-medium truncate" style={{ color: isSelected ? C.blue : C.fg }}>
                      {u.display_name}
                    </span>
                    <RoleBadge role={u.role} />
                  </div>
                  <div className="flex items-center justify-between">
                    <span className="text-[11px] truncate" style={{ color: C.muted }}>@{u.username}</span>
                    {u.active_session_count > 0 && (
                      <span className="flex items-center gap-1 text-[10px] tabular-nums flex-shrink-0"
                        style={{ color: C.success }}>
                        <span className="w-1.5 h-1.5 rounded-full inline-block" style={{ background: C.success }} />
                        {u.active_session_count}
                      </span>
                    )}
                  </div>
                </div>
              </button>
            );
          })}
        </div>

        {/* Detail pane */}
        <div className="flex-1 flex flex-col min-h-0 overflow-y-auto">
          {/* Detail header */}
          <div className="flex items-start justify-between px-5 py-4 flex-shrink-0 border-b"
            style={{ borderColor: C.border, background: C.card }}>
            <div className="flex items-center gap-3">
              <div className="w-10 h-10 rounded-full flex items-center justify-center text-[14px] font-bold flex-shrink-0"
                style={{ background: user.avatarColor, color: "#fff", opacity: user.enabled ? 1 : 0.5 }}>
                {initials(user)}
              </div>
              <div>
                <div className="flex items-center gap-2 mb-0.5">
                  <h1 className="text-[16px] font-semibold" style={{ color: C.fg }}>{user.display_name}</h1>
                  <RoleBadge role={user.role} />
                  {!user.enabled && (
                    <span className="text-[10px] font-semibold uppercase px-1.5 py-0.5"
                      style={{ background: C.faint, color: C.muted, borderRadius: 2 }}>Disabled</span>
                  )}
                </div>
                <div className="flex items-center gap-3 text-[11px]" style={{ color: C.muted }}>
                  <span>@{user.username}</span>
                  {user.email && <span>{user.email}</span>}
                  <span className="font-mono text-[10px]">{user.id}</span>
                </div>
              </div>
            </div>
            <div className="flex items-center gap-2 flex-shrink-0 mt-0.5">
              {user.role !== "OWNER" && (
                <>
                  <button className="text-[12px] font-medium px-3 py-1.5 border transition-colors"
                    style={{ color: C.muted, borderColor: C.border, borderRadius: 4 }}>Edit</button>
                  <button className="text-[12px] font-medium px-3 py-1.5 border transition-colors"
                    style={{ color: C.muted, borderColor: C.border, borderRadius: 4 }}>
                    {user.enabled ? "Disable" : "Enable"}
                  </button>
                  <button className="text-[12px] font-medium px-3 py-1.5 border transition-colors hover:border-[#E05252] hover:text-[#E05252]"
                    style={{ color: C.muted, borderColor: C.border, borderRadius: 4 }}>Delete</button>
                </>
              )}
            </div>
          </div>

          {/* Tabs */}
          <div className="flex items-center gap-0 border-b flex-shrink-0 px-5"
            style={{ borderColor: C.border, background: C.card }}>
            {(["overview", "permissions", "preferences"] as const).map(t => (
              <button key={t} onClick={() => setTab(t)}
                className="text-[12px] font-medium px-3 py-2.5 capitalize border-b-2 transition-colors"
                style={{
                  borderColor: tab === t ? C.blue : "transparent",
                  color: tab === t ? C.blue : C.muted,
                }}>
                {t}
              </button>
            ))}
          </div>

          {/* Tab content */}
          <div className="px-5 py-5 space-y-5">

            {tab === "overview" && (
              <>
                {/* Stats row */}
                <div className="grid grid-cols-4 gap-3">
                  {[
                    { label: "Last sign-in",     value: relTime(user.last_sign_in_time), color: user.last_sign_in_time ? C.fg : C.muted },
                    { label: "Active streams",   value: user.active_session_count,       color: user.active_session_count > 0 ? C.success : C.muted },
                    { label: "Stream limit",     value: streamsLabel(user.max_concurrent_streams), color: C.fg },
                    { label: "Member since",     value: new Date(user.create_time).toLocaleDateString(), color: C.muted },
                  ].map(({ label, value, color }) => (
                    <div key={label} className="p-3 border" style={{ background: C.card, borderColor: C.border, borderRadius: 4 }}>
                      <p className="text-[10px] font-semibold uppercase mb-1" style={{ color: C.muted, letterSpacing: "0.07em" }}>{label}</p>
                      <p className="text-[16px] font-semibold tabular-nums" style={{ color }}>{value}</p>
                    </div>
                  ))}
                </div>

                {/* Library access */}
                <section>
                  <h2 className="text-[11px] font-semibold uppercase mb-2" style={{ color: C.muted, letterSpacing: "0.07em" }}>Library Access</h2>
                  <div className="p-4 border" style={{ background: C.card, borderColor: C.border, borderRadius: 4 }}>
                    {user.library_ids.length === 0 ? (
                      <div className="flex items-center gap-2">
                        <div className="w-1.5 h-1.5 rounded-full" style={{ background: C.success }} />
                        <span className="text-[12px]" style={{ color: C.fg }}>All libraries</span>
                        <span className="text-[11px]" style={{ color: C.muted }}>— no restrictions configured</span>
                      </div>
                    ) : (
                      <div className="space-y-1.5">
                        <p className="text-[11px] mb-2" style={{ color: C.muted }}>Restricted to {user.library_ids.length} {user.library_ids.length === 1 ? "library" : "libraries"}:</p>
                        {user.library_ids.map(id => (
                          <div key={id} className="flex items-center gap-2">
                            <div className="w-1.5 h-1.5 rounded-full" style={{ background: C.blue }} />
                            <span className="text-[12px] font-mono" style={{ color: C.fg }}>{id}</span>
                          </div>
                        ))}
                      </div>
                    )}
                  </div>
                </section>

                {/* Permission overrides summary */}
                {user.permission_overrides.length > 0 && (
                  <section>
                    <h2 className="text-[11px] font-semibold uppercase mb-2" style={{ color: C.muted, letterSpacing: "0.07em" }}>Permission Overrides</h2>
                    <div className="p-4 border flex flex-wrap gap-2" style={{ background: C.card, borderColor: C.border, borderRadius: 4 }}>
                      {user.permission_overrides.map(o => {
                        const added = o.startsWith("+");
                        return (
                          <span key={o} className="text-[11px] font-mono px-2 py-0.5"
                            style={{ background: added ? C.successBg : C.dangerBg, color: added ? C.success : C.danger, borderRadius: 2 }}>
                            {o}
                          </span>
                        );
                      })}
                    </div>
                  </section>
                )}

                {/* API Keys placeholder */}
                <section>
                  <div className="flex items-center justify-between mb-2">
                    <h2 className="text-[11px] font-semibold uppercase" style={{ color: C.muted, letterSpacing: "0.07em" }}>API Keys</h2>
                    <button className="text-[11px] font-medium px-2 py-1 border"
                      style={{ color: C.muted, borderColor: C.border, borderRadius: 3 }}>
                      + New Key  {/* POST /v1/users/{user}/apiKeys */}
                    </button>
                  </div>
                  <div className="p-4 border" style={{ background: C.card, borderColor: C.border, borderRadius: 4 }}>
                    <p className="text-[12px]" style={{ color: C.muted }}>No API keys — keys are created per user and inherit their role permissions.</p>
                  </div>
                </section>
              </>
            )}

            {tab === "permissions" && (
              <section>
                <p className="text-[12px] mb-4" style={{ color: C.muted }}>
                  Resolved permissions for this user. Overrides are applied on top of the <RoleBadge role={user.role} /> role defaults.
                </p>
                <div className="border overflow-hidden" style={{ borderColor: C.border, borderRadius: 4 }}>
                  <table className="w-full border-collapse">
                    <thead>
                      <tr style={{ background: C.card, borderBottom: `1px solid ${C.border}` }}>
                        {["Permission", "Role default", "Override", "Resolved"].map((h, i) => (
                          <th key={h} className="text-left px-4 py-2 text-[10px] font-semibold uppercase"
                            style={{ color: C.muted, letterSpacing: "0.07em", borderRight: i < 3 ? `1px solid ${C.border}` : "none" }}>
                            {h}
                          </th>
                        ))}
                      </tr>
                    </thead>
                    <tbody>
                      {ALL_PERMISSIONS.map((perm, i) => {
                        const roleDefault = ROLE_DEFAULTS[user.role].includes(perm.id);
                        const addOverride = user.permission_overrides.includes(`+${perm.id}`);
                        const removeOverride = user.permission_overrides.includes(`-${perm.id}`);
                        const resolved = user.permissions.includes(perm.id);
                        return (
                          <tr key={perm.id} style={{ background: i % 2 === 0 ? C.card : "transparent", borderBottom: `1px solid ${C.border}` }}>
                            <td className="px-4 py-3" style={{ borderRight: `1px solid ${C.border}` }}>
                              <p className="text-[12px] font-medium" style={{ color: C.fg }}>{perm.label}</p>
                              <p className="text-[11px]" style={{ color: C.muted }}>{perm.description}</p>
                            </td>
                            <td className="px-4 py-3 text-center" style={{ borderRight: `1px solid ${C.border}` }}>
                              <div className="flex justify-center">
                                <span className="text-[11px]" style={{ color: roleDefault ? C.success : C.muted }}>
                                  {roleDefault ? "✓ Granted" : "—"}
                                </span>
                              </div>
                            </td>
                            <td className="px-4 py-3 text-center" style={{ borderRight: `1px solid ${C.border}` }}>
                              {addOverride && <span className="text-[11px] font-mono" style={{ color: C.success }}>+{perm.id}</span>}
                              {removeOverride && <span className="text-[11px] font-mono" style={{ color: C.danger }}>-{perm.id}</span>}
                              {!addOverride && !removeOverride && <span className="text-[11px]" style={{ color: C.muted }}>—</span>}
                            </td>
                            <td className="px-4 py-3 text-center">
                              <span className={`text-[11px] font-semibold`} style={{ color: resolved ? C.success : C.muted }}>
                                {resolved ? "✓ Yes" : "✗ No"}
                              </span>
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
                {user.role === "OWNER" && (
                  <p className="text-[11px] mt-3" style={{ color: C.muted }}>
                    Owner permissions are non-removable and cannot be overridden.
                  </p>
                )}
              </section>
            )}

            {tab === "preferences" && (
              <div className="grid grid-cols-2 gap-4">
                {[
                  { label: "Audio Language",        value: user.preferred_audio_language    || "Not set", mono: true },
                  { label: "Subtitle Language",     value: user.preferred_subtitle_language || "Not set", mono: true },
                  { label: "Subtitles by Default",  value: user.subtitles_enabled ? "On" : "Off",        mono: false },
                  { label: "Auto-play Next",        value: user.auto_play_next   ? "On" : "Off",         mono: false },
                  { label: "Max Streaming Bitrate", value: user.max_streaming_bitrate_bps === 0 ? "Unlimited" : fmtBitrate(user.max_streaming_bitrate_bps), mono: true },
                ].map(({ label, value, mono }) => (
                  <div key={label} className="p-4 border" style={{ background: C.card, borderColor: C.border, borderRadius: 4 }}>
                    <p className="text-[10px] font-semibold uppercase mb-1" style={{ color: C.muted, letterSpacing: "0.07em" }}>{label}</p>
                    <p className={`text-[14px] font-semibold ${mono ? "font-mono" : ""}`} style={{ color: C.fg }}>{value}</p>
                  </div>
                ))}
              </div>
            )}

          </div>
        </div>
      </div>
    </div>
  );
}

// ─── Transcode Profiles ────────────────────────────────────────────────────────
interface TranscodeProfile {
  id: string;
  display_name: string;
  description: string;
  enabled: boolean;
  kind: "VIDEO" | "AUDIO";
  // VIDEO
  codec?: string;
  width?: number;
  height?: number;
  crf?: number;
  bitrate_bps?: number;
  preset?: string;
  pixel_format?: string;
  dynamic_range_handling?: "PRESERVE" | "TONEMAP" | "PASSTHROUGH_OR_TONEMAP";
  // AUDIO
  audio_codec?: string;
  audio_channels?: number;
  audio_bitrate_bps?: number;
  audio_sample_rate_hz?: number;
  audio_track_mode?: "ALL" | "DEFAULT_ONLY" | "BY_LANGUAGE" | "ORIGINAL_PLUS_PREFERRED";
  audio_language_codes?: string[];
  audio_max_tracks?: number;
  audio_include_commentary?: boolean;
  audio_max_channels?: number;
  // shared
  skip_if_source_smaller?: boolean;
  hw_mode?: "DISABLED" | "PREFERRED" | "REQUIRED";
  hw_backends?: string[];
  hw_decode?: boolean;
  hw_encode?: boolean;
  tonemap_on_gpu?: boolean;
  worker_selector?: Record<string, string>;
  rendition_count: number;
  create_time: string;
  update_time: string;
}

const TRANSCODE_PROFILES: TranscodeProfile[] = [
  {
    id: "tp_4k_hevc_hdr",
    display_name: "4K HEVC HDR",
    description: "Archival 4K rung preserving HDR10. Runs on GPU when available.",
    enabled: true,
    kind: "VIDEO",
    codec: "hevc",
    width: 3840,
    height: 2160,
    crf: 18,
    preset: "slow",
    pixel_format: "yuv420p10le",
    dynamic_range_handling: "PRESERVE",
    skip_if_source_smaller: true,
    hw_mode: "PREFERRED",
    hw_backends: ["NVENC", "VAAPI"],
    hw_decode: true,
    hw_encode: true,
    tonemap_on_gpu: false,
    worker_selector: { gpu: "true" },
    rendition_count: 612,
    create_time: "2026-01-12T09:14:00Z",
    update_time: "2026-08-03T17:30:00Z",
  },
  {
    id: "tp_1080p_hevc_sdr",
    display_name: "1080p HEVC SDR",
    description: "Primary delivery rung. Tonemaps HDR sources to SDR for compatibility.",
    enabled: true,
    kind: "VIDEO",
    codec: "hevc",
    width: 1920,
    height: 1080,
    crf: 22,
    preset: "medium",
    pixel_format: "yuv420p",
    dynamic_range_handling: "TONEMAP",
    skip_if_source_smaller: false,
    hw_mode: "PREFERRED",
    hw_backends: ["NVENC", "QSV", "VAAPI"],
    hw_decode: true,
    hw_encode: true,
    tonemap_on_gpu: true,
    rendition_count: 1847,
    create_time: "2026-01-12T09:14:00Z",
    update_time: "2026-07-21T11:05:00Z",
  },
  {
    id: "tp_720p_h264",
    display_name: "720p H.264",
    description: "Compatibility rung for older clients and slower networks.",
    enabled: true,
    kind: "VIDEO",
    codec: "h264",
    width: 1280,
    height: 720,
    crf: 23,
    preset: "fast",
    pixel_format: "yuv420p",
    dynamic_range_handling: "TONEMAP",
    skip_if_source_smaller: false,
    hw_mode: "PREFERRED",
    hw_backends: ["NVENC", "QSV"],
    hw_decode: true,
    hw_encode: false,
    tonemap_on_gpu: false,
    rendition_count: 1823,
    create_time: "2026-01-12T09:14:00Z",
    update_time: "2026-04-09T08:44:00Z",
  },
  {
    id: "tp_480p_h264",
    display_name: "480p H.264",
    description: "Low-bandwidth rung. Rarely needed on modern networks.",
    enabled: false,
    kind: "VIDEO",
    codec: "h264",
    width: 854,
    height: 480,
    crf: 24,
    preset: "fast",
    pixel_format: "yuv420p",
    dynamic_range_handling: "TONEMAP",
    skip_if_source_smaller: true,
    hw_mode: "DISABLED",
    rendition_count: 94,
    create_time: "2026-01-12T09:14:00Z",
    update_time: "2026-01-12T09:14:00Z",
  },
  {
    id: "tp_aac_stereo",
    display_name: "AAC Stereo",
    description: "Default audio profile. Captures all tracks and downmixes surround to stereo.",
    enabled: true,
    kind: "AUDIO",
    audio_codec: "aac",
    audio_channels: 2,
    audio_bitrate_bps: 192_000,
    audio_sample_rate_hz: 48_000,
    audio_track_mode: "ALL",
    audio_max_tracks: 0,
    audio_include_commentary: false,
    audio_max_channels: 2,
    skip_if_source_smaller: false,
    hw_mode: "DISABLED",
    rendition_count: 3821,
    create_time: "2026-01-12T09:14:00Z",
    update_time: "2026-09-01T14:22:00Z",
  },
];

function drLabel(dr: TranscodeProfile["dynamic_range_handling"]) {
  if (dr === "PRESERVE") return "Preserve HDR";
  if (dr === "TONEMAP") return "Tonemap → SDR";
  if (dr === "PASSTHROUGH_OR_TONEMAP") return "Passthrough / Tonemap";
  return "—";
}

function fmtBitrate(bps: number) {
  if (bps >= 1_000_000) return `${(bps / 1_000_000).toFixed(1)} Mbps`;
  if (bps >= 1_000) return `${(bps / 1_000).toFixed(0)} kbps`;
  return `${bps} bps`;
}

function ProfileChip({ label, value, mono = false }: { label: string; value: React.ReactNode; mono?: boolean }) {
  return (
    <div className="flex flex-col gap-0.5">
      <span className="text-[10px] font-semibold uppercase tracking-wider" style={{ color: C.muted, letterSpacing: "0.07em" }}>{label}</span>
      <span className={`text-[12px] ${mono ? "font-mono" : "font-medium"}`} style={{ color: C.fg }}>{value}</span>
    </div>
  );
}

function TogglePill({ on }: { on: boolean }) {
  return (
    <div className="relative inline-flex items-center cursor-pointer" style={{ width: 32, height: 18 }}>
      <div className="w-full h-full rounded-full transition-colors" style={{ background: on ? C.blue : C.faint }} />
      <div className="absolute transition-transform rounded-full bg-white" style={{ width: 12, height: 12, left: 3, transform: on ? "translateX(14px)" : "translateX(0)" }} />
    </div>
  );
}

function TranscodeProfilesView() {
  const [selectedId, setSelectedId] = useState<string>(TRANSCODE_PROFILES[0].id);
  const selected = TRANSCODE_PROFILES.find(p => p.id === selectedId)!;

  const videoProfiles = TRANSCODE_PROFILES.filter(p => p.kind === "VIDEO");
  const audioProfiles = TRANSCODE_PROFILES.filter(p => p.kind === "AUDIO");

  function ProfileRow({ p }: { p: TranscodeProfile }) {
    const isSelected = p.id === selectedId;
    const spec = p.kind === "VIDEO"
      ? `${p.codec?.toUpperCase()} · ${p.width}×${p.height}`
      : `${p.audio_codec?.toUpperCase()} · ${p.audio_channels === 2 ? "Stereo" : `${p.audio_channels}ch`} · ${fmtBitrate(p.audio_bitrate_bps ?? 0)}`;
    return (
      <button onClick={() => setSelectedId(p.id)} className="w-full text-left px-3 py-2.5 flex flex-col gap-0.5 transition-colors"
        style={{
          background: isSelected ? C.blueBg : "transparent",
          borderLeft: isSelected ? `2px solid ${C.blue}` : "2px solid transparent",
          cursor: "pointer",
        }}>
        <div className="flex items-center justify-between gap-2">
          <span className="text-[12px] font-medium truncate" style={{ color: isSelected ? C.blue : C.fg }}>{p.display_name}</span>
          <div className="flex items-center gap-1.5 flex-shrink-0">
            <span className="text-[10px] tabular-nums" style={{ color: C.muted }}>{p.rendition_count.toLocaleString()}</span>
            <TogglePill on={p.enabled} />
          </div>
        </div>
        <span className="text-[11px] font-mono" style={{ color: C.muted }}>{spec}</span>
      </button>
    );
  }

  return (
    <div className="flex-1 flex min-h-0 overflow-hidden" style={{ background: C.surface }}>
      {/* ── Left: profile list ──────────────────────────────────────── */}
      <div className="flex flex-col flex-shrink-0 border-r overflow-y-auto" style={{ width: 260, borderColor: C.border }}>
        <div className="flex items-center justify-between px-3 py-3 flex-shrink-0 border-b" style={{ borderColor: C.border, background: C.card }}>
          <span className="text-[12px] font-semibold" style={{ color: C.fg }}>Profiles</span>
          <button className="flex items-center gap-1 text-[11px] font-medium px-2 py-1 text-white"
            style={{ background: C.blue, borderRadius: 3 }}>
            <Svg d={P.plus} size={11} sw={2.5} /> New
          </button>
        </div>

        <div className="py-1">
          <div className="px-3 pt-2 pb-1">
            <span className="text-[10px] font-semibold uppercase" style={{ color: C.muted, letterSpacing: "0.07em" }}>Video</span>
          </div>
          {videoProfiles.map(p => <ProfileRow key={p.id} p={p} />)}
        </div>

        <div className="border-t py-1" style={{ borderColor: C.border }}>
          <div className="px-3 pt-2 pb-1">
            <span className="text-[10px] font-semibold uppercase" style={{ color: C.muted, letterSpacing: "0.07em" }}>Audio</span>
          </div>
          {audioProfiles.map(p => <ProfileRow key={p.id} p={p} />)}
        </div>
      </div>

      {/* ── Right: profile detail ────────────────────────────────────── */}
      <div className="flex-1 flex flex-col min-h-0 overflow-y-auto">
        {/* Header */}
        <div className="flex items-start justify-between px-5 py-4 flex-shrink-0 border-b" style={{ borderColor: C.border, background: C.card }}>
          <div>
            <div className="flex items-center gap-2 mb-0.5">
              <span className="text-[10px] font-semibold uppercase px-1.5 py-0.5"
                style={{ background: selected.kind === "VIDEO" ? C.blueBg : "rgba(52,201,122,0.12)", color: selected.kind === "VIDEO" ? C.blue : C.success, borderRadius: 2, letterSpacing: "0.06em" }}>
                {selected.kind}
              </span>
              {!selected.enabled && (
                <span className="text-[10px] font-semibold uppercase px-1.5 py-0.5" style={{ background: C.faint, color: C.muted, borderRadius: 2 }}>DISABLED</span>
              )}
            </div>
            <h1 className="text-[16px] font-semibold" style={{ color: C.fg }}>{selected.display_name}</h1>
            {selected.description && (
              <p className="text-[12px] mt-0.5" style={{ color: C.muted }}>{selected.description}</p>
            )}
          </div>
          <div className="flex items-center gap-2 flex-shrink-0 mt-0.5">
            <button className="text-[12px] font-medium px-3 py-1.5 border" style={{ color: C.muted, borderColor: C.border, borderRadius: 4 }}>Edit</button>
            <button className="text-[12px] font-medium px-3 py-1.5 border hover:border-[#E05252] hover:text-[#E05252] transition-colors" style={{ color: C.muted, borderColor: C.border, borderRadius: 4 }}>Delete</button>
          </div>
        </div>

        {/* Detail body */}
        <div className="px-5 py-5 space-y-6">

          {/* Stats strip */}
          <div className="flex items-center gap-4 p-3 border" style={{ background: C.card, borderColor: C.border, borderRadius: 4 }}>
            <div className="flex flex-col gap-0.5">
              <span className="text-[10px] font-semibold uppercase" style={{ color: C.muted, letterSpacing: "0.07em" }}>Renditions</span>
              <span className="text-[20px] font-semibold tabular-nums" style={{ color: C.fg }}>{selected.rendition_count.toLocaleString()}</span>
            </div>
            <div className="w-px self-stretch" style={{ background: C.border }} />
            <div className="flex flex-col gap-0.5">
              <span className="text-[10px] font-semibold uppercase" style={{ color: C.muted, letterSpacing: "0.07em" }}>Enabled</span>
              <div className="flex items-center gap-2 mt-1">
                <TogglePill on={selected.enabled} />
                <span className="text-[12px]" style={{ color: selected.enabled ? C.success : C.muted }}>{selected.enabled ? "Active" : "Disabled"}</span>
              </div>
            </div>
            <div className="w-px self-stretch" style={{ background: C.border }} />
            <div className="flex flex-col gap-0.5">
              <span className="text-[10px] font-semibold uppercase" style={{ color: C.muted, letterSpacing: "0.07em" }}>Created</span>
              <span className="text-[12px] tabular-nums" style={{ color: C.fg }}>{new Date(selected.create_time).toLocaleDateString()}</span>
            </div>
            <div className="flex flex-col gap-0.5">
              <span className="text-[10px] font-semibold uppercase" style={{ color: C.muted, letterSpacing: "0.07em" }}>Updated</span>
              <span className="text-[12px] tabular-nums" style={{ color: C.fg }}>{new Date(selected.update_time).toLocaleDateString()}</span>
            </div>
            <div className="flex-1" />
            <div className="text-[11px] font-mono" style={{ color: C.muted }}>{selected.id}</div>
          </div>

          {/* Encode spec */}
          {selected.kind === "VIDEO" && (
            <section>
              <h2 className="text-[11px] font-semibold uppercase mb-3" style={{ color: C.muted, letterSpacing: "0.07em" }}>Video Encode</h2>
              <div className="grid grid-cols-4 gap-x-6 gap-y-4 p-4 border" style={{ background: C.card, borderColor: C.border, borderRadius: 4 }}>
                <ProfileChip label="Codec" value={selected.codec?.toUpperCase()} />
                <ProfileChip label="Resolution" value={`${selected.width} × ${selected.height}`} mono />
                <ProfileChip label="CRF" value={selected.crf} mono />
                <ProfileChip label="Preset" value={selected.preset} mono />
                <ProfileChip label="Pixel Format" value={selected.pixel_format} mono />
                <ProfileChip label="Dynamic Range" value={drLabel(selected.dynamic_range_handling)} />
                <ProfileChip label="Skip if Smaller" value={selected.skip_if_source_smaller ? "Yes" : "No"} />
              </div>
            </section>
          )}

          {selected.kind === "AUDIO" && (
            <section>
              <h2 className="text-[11px] font-semibold uppercase mb-3" style={{ color: C.muted, letterSpacing: "0.07em" }}>Audio Encode</h2>
              <div className="grid grid-cols-4 gap-x-6 gap-y-4 p-4 border" style={{ background: C.card, borderColor: C.border, borderRadius: 4 }}>
                <ProfileChip label="Codec" value={selected.audio_codec?.toUpperCase()} />
                <ProfileChip label="Channels" value={selected.audio_channels === 2 ? "Stereo (2)" : `${selected.audio_channels}ch`} mono />
                <ProfileChip label="Bitrate" value={fmtBitrate(selected.audio_bitrate_bps ?? 0)} mono />
                <ProfileChip label="Sample Rate" value={`${((selected.audio_sample_rate_hz ?? 0) / 1000).toFixed(0)} kHz`} mono />
                <ProfileChip label="Skip if Smaller" value={selected.skip_if_source_smaller ? "Yes" : "No"} />
              </div>
            </section>
          )}

          {/* Audio track selection (AUDIO only) */}
          {selected.kind === "AUDIO" && (
            <section>
              <h2 className="text-[11px] font-semibold uppercase mb-3" style={{ color: C.muted, letterSpacing: "0.07em" }}>Track Selection</h2>
              <div className="grid grid-cols-4 gap-x-6 gap-y-4 p-4 border" style={{ background: C.card, borderColor: C.border, borderRadius: 4 }}>
                <ProfileChip label="Mode" value={
                  { ALL: "All tracks", DEFAULT_ONLY: "Default only", BY_LANGUAGE: "By language", ORIGINAL_PLUS_PREFERRED: "Original + preferred" }[selected.audio_track_mode ?? "ALL"]
                } />
                <ProfileChip label="Languages" value={selected.audio_language_codes?.length ? selected.audio_language_codes.join(", ") : "Any"} mono />
                <ProfileChip label="Max Tracks" value={selected.audio_max_tracks === 0 ? "Unbounded" : selected.audio_max_tracks} mono />
                <ProfileChip label="Max Channels" value={selected.audio_max_channels === 0 ? "Preserve" : `${selected.audio_max_channels}ch downmix`} mono />
                <ProfileChip label="Commentary" value={selected.audio_include_commentary ? "Included" : "Excluded"} />
              </div>
            </section>
          )}

          {/* Hardware acceleration */}
          <section>
            <h2 className="text-[11px] font-semibold uppercase mb-3" style={{ color: C.muted, letterSpacing: "0.07em" }}>Hardware Acceleration</h2>
            <div className="grid grid-cols-4 gap-x-6 gap-y-4 p-4 border" style={{ background: C.card, borderColor: C.border, borderRadius: 4 }}>
              <ProfileChip label="Mode" value={
                selected.hw_mode === "DISABLED" ? "Software only"
                : selected.hw_mode === "REQUIRED" ? "Required"
                : "Preferred"
              } />
              {selected.hw_mode !== "DISABLED" && (
                <>
                  <ProfileChip label="Backends" value={selected.hw_backends?.join(", ") ?? "Any"} mono />
                  <ProfileChip label="HW Decode" value={selected.hw_decode ? "Enabled" : "Disabled"} />
                  <ProfileChip label="HW Encode" value={selected.hw_encode ? "Enabled" : "Disabled"} />
                  {selected.kind === "VIDEO" && (
                    <ProfileChip label="GPU Tonemap" value={selected.tonemap_on_gpu ? "Enabled" : "Disabled"} />
                  )}
                </>
              )}
            </div>
          </section>

          {/* Worker selector */}
          <section>
            <h2 className="text-[11px] font-semibold uppercase mb-3" style={{ color: C.muted, letterSpacing: "0.07em" }}>Worker Selector</h2>
            <div className="p-4 border" style={{ background: C.card, borderColor: C.border, borderRadius: 4 }}>
              {selected.worker_selector && Object.keys(selected.worker_selector).length > 0 ? (
                <div className="flex flex-wrap gap-2">
                  {Object.entries(selected.worker_selector).map(([k, v]) => (
                    <span key={k} className="text-[11px] font-mono px-2 py-0.5" style={{ background: C.faint, color: C.fg, borderRadius: 2 }}>
                      {k}={v}
                    </span>
                  ))}
                </div>
              ) : (
                <span className="text-[12px]" style={{ color: C.muted }}>Any worker — no selector configured</span>
              )}
            </div>
          </section>

        </div>
      </div>
    </div>
  );
}

// ─── Settings helpers ─────────────────────────────────────────────────────────
function SettingsRow({
  label, description, children,
}: { label: string; description?: string; children: React.ReactNode }) {
  return (
    <div className="flex items-start justify-between gap-8 py-4 border-b" style={{ borderColor: C.border }}>
      <div className="flex-1 min-w-0">
        <p className="text-[13px] font-medium" style={{ color: C.fg }}>{label}</p>
        {description && <p className="text-[11px] mt-0.5" style={{ color: C.muted }}>{description}</p>}
      </div>
      <div className="flex-shrink-0 flex items-center">{children}</div>
    </div>
  );
}

function SettingsInput({ value, width = 220 }: { value: string; width?: number }) {
  return (
    <input readOnly defaultValue={value}
      className="text-[12px] px-2.5 py-1.5 border outline-none focus:border-[#6366F1]"
      style={{ width, background: C.surface, color: C.fg, borderColor: C.border, borderRadius: 4 }} />
  );
}

function SettingsSelect({ value, options, onChange }: { value: string; options: string[]; onChange?: (v: string) => void }) {
  return (
    <select value={value} onChange={e => onChange?.(e.target.value)}
      className="text-[12px] px-2.5 py-1.5 border outline-none appearance-none pr-7"
      style={{ background: C.surface, color: C.fg, borderColor: C.border, borderRadius: 4, minWidth: 180 }}>
      {options.map(o => <option key={o}>{o}</option>)}
    </select>
  );
}

function SettingsSection({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <section>
      <h2 className="text-[10px] font-semibold uppercase mb-1" style={{ color: C.muted, letterSpacing: "0.08em" }}>{title}</h2>
      <div className="border" style={{ background: C.card, borderColor: C.border, borderRadius: 4 }}>
        <div className="px-4">{children}</div>
      </div>
    </section>
  );
}

// ─── Server Settings ──────────────────────────────────────────────────────────
function ServerSettingsView() {
  const [activeTab, setActiveTab] = useState<string>("General");
  const [transcriptionModel, setTranscriptionModel] = useState("BASE");
  const tabs = ["General", "Transcoding", "Playback", "Scanning", "Subtitles", "Transcription", "Trickplay", "Markers", "Workers", "Image Cache", "Auth", "Search"];

  return (
    <div className="flex-1 flex flex-col min-h-0" style={{ background: C.surface }}>
      {/* Header */}
      <div className="flex items-center justify-between px-5 py-3 flex-shrink-0 border-b"
        style={{ borderColor: C.border, background: C.card }}>
        <div>
          <h1 className="text-[14px] font-semibold" style={{ color: C.fg }}>Server Settings</h1>
          <p className="text-[11px] mt-0.5" style={{ color: C.muted }}>PATCH /v1/settings — changes apply immediately</p>
        </div>
        <button className="text-[12px] font-medium px-3 py-1.5 text-white"
          style={{ background: C.blue, borderRadius: 4 }}>Save Changes</button>
      </div>

      {/* Tab rail */}
      <div className="flex items-center gap-0 border-b flex-shrink-0 px-5 overflow-x-auto"
        style={{ borderColor: C.border, background: C.card }}>
        {tabs.map(t => (
          <button key={t} onClick={() => setActiveTab(t)}
            className="text-[12px] font-medium px-3 py-2.5 whitespace-nowrap border-b-2 transition-colors"
            style={{ borderColor: activeTab === t ? C.blue : "transparent", color: activeTab === t ? C.blue : C.muted }}>
            {t}
          </button>
        ))}
      </div>

      <div className="flex-1 overflow-y-auto px-5 py-5">
        <div className="max-w-2xl space-y-6">

          {activeTab === "General" && (
            <>
              <SettingsSection title="Server identity">
                <SettingsRow label="Server name" description="Displayed in client apps and the browser tab.">
                  <SettingsInput value="Prism" />
                </SettingsRow>
                <SettingsRow label="Metadata language" description="BCP-47 code used for TMDB requests.">
                  <SettingsInput value="en" width={100} />
                </SettingsRow>
                <SettingsRow label="Metadata region" description="Country code for region-specific release data.">
                  <SettingsInput value="US" width={100} />
                </SettingsRow>
              </SettingsSection>
              <SettingsSection title="TMDB integration">
                <SettingsRow label="API key" description="Used for all catalog metadata and artwork fetches.">
                  <div className="flex items-center gap-2">
                    <span className="text-[11px] font-mono px-2 py-1.5 border"
                      style={{ color: C.muted, borderColor: C.border, borderRadius: 4, background: C.surface }}>tmdb_••••••••</span>
                    <button className="text-[11px] font-medium px-2 py-1.5 border"
                      style={{ color: C.muted, borderColor: C.border, borderRadius: 4 }}>Replace</button>
                  </div>
                </SettingsRow>
              </SettingsSection>
            </>
          )}

          {activeTab === "Transcoding" && (
            <>
              <SettingsSection title="Concurrency">
                <SettingsRow label="Max concurrent jobs" description="Total jobs the server will run simultaneously across all workers.">
                  <SettingsInput value="4" width={80} />
                </SettingsRow>
                <SettingsRow label="Max concurrent tasks" description="Tasks (individual encode/subtitle/trickplay operations) running at once.">
                  <SettingsInput value="8" width={80} />
                </SettingsRow>
                <SettingsRow label="Default max task attempts" description="Retries before a task is permanently failed.">
                  <SettingsInput value="3" width={80} />
                </SettingsRow>
              </SettingsSection>
              <SettingsSection title="Storage placement">
                <SettingsRow label="Placement policy" description="How new jobs are assigned to storage locations.">
                  <SettingsSelect value="MOST_AVAILABLE_BYTES" options={["MOST_AVAILABLE_BYTES", "FIXED"]} />
                </SettingsRow>
                <SettingsRow label="Default storage location" description="Tie-break location under MOST_AVAILABLE_BYTES, or the only location under FIXED.">
                  <SettingsSelect value="Primary NAS" options={["Primary NAS", "Overflow SSD"]} />
                </SettingsRow>
              </SettingsSection>
              <SettingsSection title="Default task types">
                <SettingsRow label="Include transcription by default" description="Add a TRANSCRIPTION task to every new job.">
                  <TogglePill on={false} />
                </SettingsRow>
                <SettingsRow label="Include trickplay by default" description="Add a TRICKPLAY task to every new job.">
                  <TogglePill on={true} />
                </SettingsRow>
                <SettingsRow label="Include marker detection by default" description="Add a MARKER_DETECTION task to every new job.">
                  <TogglePill on={false} />
                </SettingsRow>
                <SettingsRow label="Delete renditions on source removal" description="Purge transcoded files when a source file is removed from a library.">
                  <TogglePill on={true} />
                </SettingsRow>
              </SettingsSection>
              <SettingsSection title="Default profiles">
                <SettingsRow label="Default video profile IDs" description="Video transcode profiles applied to every new job that doesn't specify its own.">
                  <SettingsInput value="profile_h265_4k, profile_h265_1080p" width={300} />
                </SettingsRow>
                <SettingsRow label="Default audio profile IDs" description="Audio profiles applied to every new job. Separate from video profiles so ladder changes don't force audio re-encodes.">
                  <SettingsInput value="profile_aac_stereo" width={300} />
                </SettingsRow>
              </SettingsSection>
              <SettingsSection title="Segment duration">
                <SettingsRow label="DASH segment duration" description="Duration of each fMP4 segment in the output manifest.">
                  <SettingsInput value="6s" width={100} />
                </SettingsRow>
              </SettingsSection>
              <SettingsSection title="Hardware acceleration">
                <SettingsRow label="Mode" description="DISABLED = software only. PREFERRED = use hardware when available. REQUIRED = only schedule to workers with a matching accelerator.">
                  <SettingsSelect value="PREFERRED" options={["DISABLED", "PREFERRED", "REQUIRED"]} />
                </SettingsRow>
                <SettingsRow label="Allowed backends" description="Restrict to specific encoder backends. Empty = any backend the worker reports.">
                  <SettingsInput value="NVENC, VAAPI" width={200} />
                </SettingsRow>
                <SettingsRow label="Device" description="Device selector for the built-in worker (e.g. /dev/dri/renderD128 for VAAPI, CUDA ordinal for NVENC).">
                  <SettingsInput value="" width={200} />
                </SettingsRow>
                <SettingsRow label="Hardware decode" description="Use hardware-accelerated decoding where available.">
                  <TogglePill on={true} />
                </SettingsRow>
                <SettingsRow label="Hardware encode" description="Use hardware-accelerated encoding where available.">
                  <TogglePill on={true} />
                </SettingsRow>
                <SettingsRow label="Allow software fallback" description="Fall back to software if no hardware worker is available. Ignored when mode = REQUIRED.">
                  <TogglePill on={true} />
                </SettingsRow>
                <SettingsRow label="Hardware codecs" description="Restrict hardware use to these output codecs only. Useful when hardware H.264 quality is poor at low bitrates.">
                  <SettingsInput value="HEVC, AV1" width={160} />
                </SettingsRow>
                <SettingsRow label="Tonemap on GPU" description="Perform HDR→SDR tonemapping on the GPU.">
                  <TogglePill on={false} />
                </SettingsRow>
                <SettingsRow label="Max concurrent HW sessions" description="Consumer NVENC GPUs cap simultaneous encode sessions; 0 = unlimited.">
                  <SettingsInput value="0" width={80} />
                </SettingsRow>
              </SettingsSection>
            </>
          )}

          {activeTab === "Playback" && (
            <>
              <SettingsSection title="Stream limits">
                <SettingsRow label="Max streams per user" description="0 = unlimited. Overridable per user.">
                  <SettingsInput value="4" width={80} />
                </SettingsRow>
                <SettingsRow label="Max streams total" description="Server-wide cap across all users. 0 = unlimited.">
                  <SettingsInput value="0" width={80} />
                </SettingsRow>
                <SettingsRow label="Terminate oldest on limit" description="Evict the least recently active session instead of rejecting the new stream.">
                  <TogglePill on={false} />
                </SettingsRow>
              </SettingsSection>
              <SettingsSection title="Session timeouts">
                <SettingsRow label="Idle timeout" description="Session moves to IDLE after this much silence.">
                  <SettingsInput value="60s" width={100} />
                </SettingsRow>
                <SettingsRow label="End timeout" description="IDLE session moves to ENDED after this duration.">
                  <SettingsInput value="5m" width={100} />
                </SettingsRow>
                <SettingsRow label="Terminal session retention" description="How long ENDED/TERMINATED sessions are kept for reporting.">
                  <SettingsInput value="24h" width={100} />
                </SettingsRow>
              </SettingsSection>
            </>
          )}

          {activeTab === "Scanning" && (
            <SettingsSection title="Library scanning">
              <SettingsRow label="Scan on startup" description="Run a full library scan each time the server starts.">
                <TogglePill on={true} />
              </SettingsRow>
              <SettingsRow label="Scan interval" description="Periodic rescan interval. Empty string disables periodic scanning.">
                <SettingsInput value="6h" width={100} />
              </SettingsRow>
              <SettingsRow label="Watch filesystem" description="Use inotify/FSEvents to detect new files without waiting for the next scan.">
                <TogglePill on={true} />
              </SettingsRow>
              <SettingsRow label="Ignored patterns" description="Glob patterns for files and directories the scanner should skip.">
                <SettingsInput value="*.nfo, *.jpg, Extras/**" width={260} />
              </SettingsRow>
            </SettingsSection>
          )}

          {activeTab === "Subtitles" && (
            <>
              <SettingsSection title="Import">
                <SettingsRow label="Extract embedded on scan" description="Pull text-based subtitle streams out of source containers.">
                  <TogglePill on={true} />
                </SettingsRow>
                <SettingsRow label="Import sidecar files" description="Pick up .srt / .ass / .vtt files alongside media during scan.">
                  <TogglePill on={true} />
                </SettingsRow>
                <SettingsRow label="Sidecar extensions" description="File extensions to treat as subtitle sidecars.">
                  <SettingsInput value=".srt, .ass, .vtt, .sub" width={220} />
                </SettingsRow>
                <SettingsRow label="Preferred language codes" description="BCP-47 codes for embedded streams to extract (others are ignored).">
                  <SettingsInput value="en, ja, ko" width={180} />
                </SettingsRow>
              </SettingsSection>
              <SettingsSection title="Alignment">
                <SettingsRow label="Auto-align on import" description="Run alignment when a new subtitle track is added.">
                  <TogglePill on={false} />
                </SettingsRow>
                <SettingsRow label="Auto-align after transcription" description="Align transcribed subtitles against the audio automatically.">
                  <TogglePill on={true} />
                </SettingsRow>
                <SettingsRow label="Min alignment confidence" description="Alignments below this threshold are discarded.">
                  <SettingsInput value="0.75" width={100} />
                </SettingsRow>
                <SettingsRow label="Max auto offset" description="Largest shift the aligner will apply without review.">
                  <SettingsInput value="300s" width={100} />
                </SettingsRow>
                <SettingsRow label="Allow rate adjustment by default" description="Permit the aligner to stretch or compress subtitle timing to correct drift, not just shift it.">
                  <TogglePill on={false} />
                </SettingsRow>
              </SettingsSection>
            </>
          )}

          {activeTab === "Transcription" && (
            <>
              <SettingsSection title="Whisper">
                <SettingsRow label="Enabled" description="Allow TRANSCRIPTION tasks to be scheduled.">
                  <TogglePill on={true} />
                </SettingsRow>
                <SettingsRow label="Model" description="Larger models are more accurate but slower and require more VRAM.">
                  <SettingsSelect value={transcriptionModel} options={["TINY", "TINY_EN", "BASE", "BASE_EN", "SMALL", "SMALL_EN", "MEDIUM", "LARGE_V2", "LARGE_V3", "LARGE_V3_TURBO", "DISTIL_LARGE_V3", "CUSTOM"]} onChange={setTranscriptionModel} />
                </SettingsRow>
                {transcriptionModel === "CUSTOM" && (
                  <SettingsRow label="Custom model ID" description="Model name or file path used when model = CUSTOM.">
                    <SettingsInput value="" width={240} />
                  </SettingsRow>
                )}
                <SettingsRow label="Language code" description="Force input language. Empty = auto-detect per file.">
                  <SettingsInput value="" width={100} />
                </SettingsRow>
                <SettingsRow label="Word timestamps" description="Emit word-level timing. Costs runtime and output size.">
                  <TogglePill on={false} />
                </SettingsRow>
                <SettingsRow label="Voice activity detection" description="Skip silence regions; reduces hallucinations on quiet passages.">
                  <TogglePill on={true} />
                </SettingsRow>
              </SettingsSection>
              <SettingsSection title="Runtime">
                <SettingsRow label="Device" description="Run Whisper on CPU or CUDA GPU.">
                  <SettingsSelect value="AUTO" options={["AUTO", "CPU", "CUDA"]} />
                </SettingsRow>
                <SettingsRow label="Compute type" description="Quantization level. Lower precision is faster with minimal accuracy loss.">
                  <SettingsSelect value="FLOAT16" options={["FLOAT32", "FLOAT16", "INT8_FLOAT16", "INT8"]} />
                </SettingsRow>
                <SettingsRow label="Beam size" description="Higher beams improve accuracy at cost of speed.">
                  <SettingsInput value="5" width={80} />
                </SettingsRow>
                <SettingsRow label="Max source duration" description="Guard against runaway transcriptions on very long files.">
                  <SettingsInput value="14400s" width={100} />
                </SettingsRow>
              </SettingsSection>
            </>
          )}

          {activeTab === "Trickplay" && (
            <SettingsSection title="Trickplay thumbnails">
              <SettingsRow label="Enabled" description="Generate thumbnail sprite sheets for scrubbing preview.">
                <TogglePill on={true} />
              </SettingsRow>
              <SettingsRow label="Interval" description="One thumbnail per this duration of source video.">
                <SettingsInput value="10s" width={100} />
              </SettingsRow>
              <SettingsRow label="Widths (px)" description="Comma-separated list of thumbnail widths to generate.">
                <SettingsInput value="320" width={160} />
              </SettingsRow>
              <SettingsRow label="Image format" description="JPEG is smaller; WebP is slightly better quality at same size.">
                <SettingsSelect value="jpeg" options={["jpeg", "webp"]} />
              </SettingsRow>
              <SettingsRow label="JPEG quality" description="1–100. Default 80.">
                <SettingsInput value="80" width={80} />
              </SettingsRow>
              <SettingsRow label="Tile columns" description="Thumbnails per row in the sprite sheet.">
                <SettingsInput value="10" width={80} />
              </SettingsRow>
              <SettingsRow label="Tile rows" description="Rows per sprite sheet.">
                <SettingsInput value="10" width={80} />
              </SettingsRow>
            </SettingsSection>
          )}

          {activeTab === "Markers" && (
            <SettingsSection title="Marker detection">
              <SettingsRow label="Enabled" description="Allow MARKER_DETECTION tasks to be scheduled.">
                <TogglePill on={true} />
              </SettingsRow>
              <SettingsRow label="Detect types" description="Marker types to look for. Default: INTRO and CREDITS.">
                <SettingsInput value="INTRO, CREDITS" width={200} />
              </SettingsRow>
              <SettingsRow label="Min confidence" description="Detections below this threshold are discarded.">
                <SettingsInput value="0.7" width={100} />
              </SettingsRow>
              <SettingsRow label="Min intro duration" description="Shortest a detected INTRO may plausibly be.">
                <SettingsInput value="10s" width={100} />
              </SettingsRow>
              <SettingsRow label="Max intro duration" description="Longest a detected INTRO may plausibly be. Longer results are treated as correlation artifacts.">
                <SettingsInput value="300s" width={100} />
              </SettingsRow>
              <SettingsRow label="Derive from chapters" description="Trust chapters titled 'Intro' or 'Credits' as markers without running detection.">
                <TogglePill on={true} />
              </SettingsRow>
              <SettingsRow label="Auto-detect on scan" description="Queue marker detection automatically when new items are scanned.">
                <TogglePill on={false} />
              </SettingsRow>
            </SettingsSection>
          )}

          {activeTab === "Workers" && (
            <SettingsSection title="Worker protocol">
              <SettingsRow label="Enable built-in worker" description="Run a worker in the server process itself.">
                <TogglePill on={true} />
              </SettingsRow>
              <SettingsRow label="Built-in worker max tasks" description="Concurrent task slots for the built-in worker.">
                <SettingsInput value="4" width={80} />
              </SettingsRow>
              <SettingsRow label="Lease duration" description="Workers must extend leases within this window or the task is re-queued.">
                <SettingsInput value="60s" width={100} />
              </SettingsRow>
              <SettingsRow label="Heartbeat interval" description="How often workers are expected to send a heartbeat.">
                <SettingsInput value="15s" width={100} />
              </SettingsRow>
              <SettingsRow label="Ephemeral registration TTL" description="How long an ephemeral worker registration remains valid after the last heartbeat.">
                <SettingsInput value="120s" width={100} />
              </SettingsRow>
              <SettingsRow label="Lease poll timeout" description="Long-poll cap for workers waiting for a new lease.">
                <SettingsInput value="30s" width={100} />
              </SettingsRow>
              <SettingsRow label="Max lease extensions" description="Number of times a worker may extend a lease. 0 = unlimited.">
                <SettingsInput value="0" width={80} />
              </SettingsRow>
            </SettingsSection>
          )}

          {activeTab === "Image Cache" && (
            <SettingsSection title="Image cache">
              <SettingsRow label="Cache path" description="Directory where downloaded artwork is stored on disk.">
                <SettingsInput value="/var/cache/mediaserver/images" width={280} />
              </SettingsRow>
              <SettingsRow label="Max cache size" description="Byte limit for the image cache. Oldest entries are evicted when exceeded.">
                <SettingsInput value="107374182400" width={160} />
              </SettingsRow>
              <SettingsRow label="Download on scan" description="Fetch and cache artwork automatically during library scans.">
                <TogglePill on={true} />
              </SettingsRow>
              <SettingsRow label="Cached image types" description="Which image types to cache. Uncached types are fetched on demand.">
                <SettingsInput value="POSTER, BACKDROP, LOGO, STILL" width={280} />
              </SettingsRow>
              <SettingsRow label="Allow anonymous image access" description="Serve cached images without authentication (useful for integrations that cannot set headers).">
                <TogglePill on={false} />
              </SettingsRow>
            </SettingsSection>
          )}

          {activeTab === "Auth" && (
            <>
              <SettingsSection title="Token lifetimes">
                <SettingsRow label="Access token lifetime" description="How long a signed-in access token is valid before a refresh is needed.">
                  <SettingsInput value="3600s" width={100} />
                </SettingsRow>
                <SettingsRow label="Refresh token lifetime" description="After this the user must sign in again from scratch.">
                  <SettingsInput value="2592000s" width={100} />
                </SettingsRow>
                <SettingsRow label="Delivery token lifetime" description="Short-lived tokens for segment and image delivery.">
                  <SettingsInput value="3600s" width={100} />
                </SettingsRow>
                <SettingsRow label="Worker token lifetime" description="Tokens issued to registered workers.">
                  <SettingsInput value="86400s" width={100} />
                </SettingsRow>
              </SettingsSection>
              <SettingsSection title="Password policy">
                <SettingsRow label="Minimum password length" description="">
                  <SettingsInput value="8" width={80} />
                </SettingsRow>
                <SettingsRow label="Max failed sign-in attempts" description="Lock an account after this many consecutive failures.">
                  <SettingsInput value="10" width={80} />
                </SettingsRow>
                <SettingsRow label="Sign-in lockout duration" description="How long a locked account stays locked.">
                  <SettingsInput value="900s" width={100} />
                </SettingsRow>
              </SettingsSection>
              <SettingsSection title="API keys">
                <SettingsRow label="Allow API keys" description="Let users create long-lived keys for automation and third-party clients.">
                  <TogglePill on={true} />
                </SettingsRow>
              </SettingsSection>
            </>
          )}

          {activeTab === "Search" && (
            <SettingsSection title="Search index">
              <SettingsRow label="Fuzzy search" description="Allow approximate matches for misspellings and phonetic similarities.">
                <TogglePill on={true} />
              </SettingsRow>
              <SettingsRow label="Max edit distance" description="Hard cap on fuzzy match distance. Larger = more permissive.">
                <SettingsInput value="2" width={80} />
              </SettingsRow>
              <SettingsRow label="Index file paths" description="Include source file paths in the search index.">
                <TogglePill on={true} />
              </SettingsRow>
              <SettingsRow label="Index overviews" description="Include plot text in the search index. Largest contributor to index size.">
                <TogglePill on={true} />
              </SettingsRow>
              <SettingsRow label="Suggest result limit" description="Max items returned by the typeahead suggest endpoint.">
                <SettingsInput value="10" width={80} />
              </SettingsRow>
            </SettingsSection>
          )}

        </div>
      </div>
    </div>
  );
}

// ─── Health ───────────────────────────────────────────────────────────────────
const HEALTH_COMPONENTS = [
  { name: "Database",        status: "OK"       as const, latency: "1.2ms",  detail: "SQLite 3.46 · WAL mode" },
  { name: "Migrations",      status: "OK"       as const, latency: null,     detail: "Schema v84 — up to date" },
  { name: "Storage: Primary NAS",   status: "OK" as const, latency: null, detail: "3.58 TB free · /mnt/nas/mediaserver/renditions" },
  { name: "Storage: Overflow SSD",  status: "OK" as const, latency: null, detail: "800 GB free · /mnt/ssd/overflow" },
  { name: "Storage: Archive Drive", status: "ERROR" as const, latency: null, detail: "Unreachable — /mnt/archive/cold" },
  { name: "Image cache",     status: "OK"       as const, latency: null,     detail: "42.1 GB used · /var/cache/mediaserver/images" },
  { name: "Worker registry", status: "OK"       as const, latency: "0.4ms",  detail: "2 online · 1 offline" },
  { name: "Event bus",       status: "OK"       as const, latency: null,     detail: "14 connected clients" },
  { name: "Queue",           status: "OK"       as const, latency: null,     detail: "4 queued · 2 running · 0 stalled" },
];

const QUEUE_BREAKDOWN = [
  { type: "VIDEO_RENDITION",   queued: 3, running: 2, stalled: 0 },
  { type: "AUDIO_RENDITION",   queued: 1, running: 0, stalled: 0 },
  { type: "TRICKPLAY",         queued: 0, running: 0, stalled: 0 },
  { type: "TRANSCRIPTION",     queued: 0, running: 0, stalled: 0 },
  { type: "MARKER_DETECTION",  queued: 0, running: 0, stalled: 0 },
];

function HealthView() {
  const overall = HEALTH_COMPONENTS.some(c => c.status === "ERROR") ? "DEGRADED" : "OK";
  return (
    <div className="flex-1 flex flex-col min-h-0" style={{ background: C.surface }}>
      <div className="flex items-center justify-between px-5 py-3 flex-shrink-0 border-b"
        style={{ borderColor: C.border, background: C.card }}>
        <div>
          <div className="flex items-center gap-2 mb-0.5">
            <div className="w-2 h-2 rounded-full" style={{ background: overall === "OK" ? C.success : C.warn }} />
            <h1 className="text-[14px] font-semibold" style={{ color: C.fg }}>System Health</h1>
            <span className="text-[10px] font-semibold uppercase px-1.5 py-0.5"
              style={{ background: overall === "OK" ? C.successBg : C.warnBg, color: overall === "OK" ? C.success : C.warn, borderRadius: 2 }}>
              {overall}
            </span>
          </div>
          <p className="text-[11px]" style={{ color: C.muted }}>GET /v1/health · refreshed just now</p>
        </div>
        <button className="text-[12px] font-medium px-3 py-1.5 border" style={{ color: C.muted, borderColor: C.border, borderRadius: 4 }}>
          Refresh
        </button>
      </div>

      <div className="flex-1 overflow-y-auto px-5 py-5 space-y-5">
        <div className="max-w-2xl space-y-5">

          {/* Quick stats */}
          <div className="grid grid-cols-4 gap-3">
            {[
              { label: "Active streams",  value: "2",    color: C.success },
              { label: "Online workers",  value: "2",    color: C.fg      },
              { label: "Offline workers", value: "1",    color: C.warn    },
              { label: "WS connections",  value: "14",   color: C.fg      },
            ].map(({ label, value, color }) => (
              <div key={label} className="p-3 border" style={{ background: C.card, borderColor: C.border, borderRadius: 4 }}>
                <p className="text-[10px] font-semibold uppercase mb-1" style={{ color: C.muted, letterSpacing: "0.07em" }}>{label}</p>
                <p className="text-[20px] font-semibold tabular-nums" style={{ color }}>{value}</p>
              </div>
            ))}
          </div>

          {/* Component table */}
          <section>
            <h2 className="text-[11px] font-semibold uppercase mb-2" style={{ color: C.muted, letterSpacing: "0.07em" }}>Components</h2>
            <div className="border overflow-hidden" style={{ borderColor: C.border, borderRadius: 4 }}>
              <table className="w-full border-collapse">
                <thead>
                  <tr style={{ background: C.card, borderBottom: `1px solid ${C.border}` }}>
                    {["Component", "Status", "Latency", "Detail"].map((h, i) => (
                      <th key={h} className="text-left px-4 py-2 text-[10px] font-semibold uppercase"
                        style={{ color: C.muted, letterSpacing: "0.07em", borderRight: i < 3 ? `1px solid ${C.border}` : "none" }}>
                        {h}
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {HEALTH_COMPONENTS.map((c, i) => (
                    <tr key={c.name} style={{ background: i % 2 === 0 ? C.card : "transparent", borderBottom: `1px solid ${C.border}` }}>
                      <td className="px-4 py-2.5 text-[12px] font-medium" style={{ color: C.fg, borderRight: `1px solid ${C.border}` }}>{c.name}</td>
                      <td className="px-4 py-2.5" style={{ borderRight: `1px solid ${C.border}` }}>
                        <span className="text-[10px] font-semibold uppercase px-1.5 py-0.5"
                          style={{ background: c.status === "OK" ? C.successBg : C.dangerBg, color: c.status === "OK" ? C.success : C.danger, borderRadius: 2 }}>
                          {c.status}
                        </span>
                      </td>
                      <td className="px-4 py-2.5 text-[11px] font-mono tabular-nums" style={{ color: C.muted, borderRight: `1px solid ${C.border}` }}>
                        {c.latency ?? "—"}
                      </td>
                      <td className="px-4 py-2.5 text-[11px]" style={{ color: C.muted }}>{c.detail}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </section>

          {/* Queue breakdown */}
          <section>
            <h2 className="text-[11px] font-semibold uppercase mb-2" style={{ color: C.muted, letterSpacing: "0.07em" }}>Queue by task type</h2>
            <div className="border overflow-hidden" style={{ borderColor: C.border, borderRadius: 4 }}>
              <table className="w-full border-collapse">
                <thead>
                  <tr style={{ background: C.card, borderBottom: `1px solid ${C.border}` }}>
                    {["Task Type", "Queued", "Running", "Stalled"].map((h, i) => (
                      <th key={h} className="text-left px-4 py-2 text-[10px] font-semibold uppercase"
                        style={{ color: C.muted, letterSpacing: "0.07em", borderRight: i < 3 ? `1px solid ${C.border}` : "none" }}>
                        {h}
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {QUEUE_BREAKDOWN.map((r, i) => (
                    <tr key={r.type} style={{ background: i % 2 === 0 ? C.card : "transparent", borderBottom: `1px solid ${C.border}` }}>
                      <td className="px-4 py-2 text-[11px] font-mono" style={{ color: C.fg, borderRight: `1px solid ${C.border}` }}>{r.type}</td>
                      <td className="px-4 py-2 text-[12px] tabular-nums text-right" style={{ color: r.queued > 0 ? C.warn : C.muted, borderRight: `1px solid ${C.border}` }}>{r.queued}</td>
                      <td className="px-4 py-2 text-[12px] tabular-nums text-right" style={{ color: r.running > 0 ? C.success : C.muted, borderRight: `1px solid ${C.border}` }}>{r.running}</td>
                      <td className="px-4 py-2 text-[12px] tabular-nums text-right" style={{ color: r.stalled > 0 ? C.danger : C.muted }}>{r.stalled}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </section>

          {/* Probe URLs */}
          <section>
            <h2 className="text-[11px] font-semibold uppercase mb-2" style={{ color: C.muted, letterSpacing: "0.07em" }}>Probe endpoints</h2>
            <div className="border" style={{ background: C.card, borderColor: C.border, borderRadius: 4 }}>
              {[
                { path: "GET /healthz",  note: "Liveness · unauthenticated · plain text",  status: "200 ok" },
                { path: "GET /readyz",   note: "Readiness · unauthenticated · JSON checks", status: "200" },
                { path: "GET /v1/health",note: "Detailed report · SERVER_MANAGE required",  status: "200" },
              ].map((p, i) => (
                <div key={p.path} className="flex items-center justify-between px-4 py-3 border-b last:border-0"
                  style={{ borderColor: C.border }}>
                  <div>
                    <span className="text-[12px] font-mono" style={{ color: C.fg }}>{p.path}</span>
                    <span className="text-[11px] ml-3" style={{ color: C.muted }}>{p.note}</span>
                  </div>
                  <span className="text-[11px] font-semibold tabular-nums" style={{ color: C.success }}>{p.status}</span>
                </div>
              ))}
            </div>
          </section>

        </div>
      </div>
    </div>
  );
}

// ─── API Keys ─────────────────────────────────────────────────────────────────
interface ApiKey {
  id: string; prefix: string; label: string; username: string;
  userColor: string; created: string; last_used: string | null;
  permissions: string[]; expires: string | null;
}
const API_KEYS: ApiKey[] = [
  { id: "k_9a1b", prefix: "msk_prod_9a1b",   label: "Infuse integration",   username: "aaron",     userColor: "#6366F1", created: "2026-02-01", last_used: "2026-09-10", permissions: ["LIBRARY_READ"], expires: null },
  { id: "k_c3d4", prefix: "msk_home_c3d4",   label: "Home automation",      username: "aaron",     userColor: "#6366F1", created: "2026-03-15", last_used: "2026-09-09", permissions: ["LIBRARY_READ", "TRANSCODE_MANAGE"], expires: null },
  { id: "k_e5f6", prefix: "msk_auto_e5f6",   label: "CI metadata refresh",  username: "maya",      userColor: "#34C97A", created: "2026-05-20", last_used: "2026-09-08", permissions: ["METADATA_EDIT"], expires: "2026-12-31" },
  { id: "k_g7h8", prefix: "msk_scan_g7h8",   label: "Scanner bot",          username: "dev_scanner",userColor:"#64748B", created: "2026-06-11", last_used: null,          permissions: ["LIBRARY_READ"], expires: null },
];

function ApiKeysView() {
  const [hov, setHov] = useState<string | null>(null);
  return (
    <div className="flex-1 flex flex-col min-h-0" style={{ background: C.surface }}>
      <div className="flex items-center justify-between px-5 py-3 flex-shrink-0 border-b"
        style={{ borderColor: C.border, background: C.card }}>
        <div>
          <h1 className="text-[14px] font-semibold" style={{ color: C.fg }}>API Keys</h1>
          <p className="text-[11px] mt-0.5" style={{ color: C.muted }}>
            {API_KEYS.length} keys · GET /v1/users/{"{user}"}/apiKeys
          </p>
        </div>
        <button className="flex items-center gap-1.5 text-[12px] font-medium px-3 py-1.5 text-white"
          style={{ background: C.blue, borderRadius: 4 }}>
          <Svg d={P.plus} size={13} sw={2} /> New Key
        </button>
      </div>

      <div className="flex-1 overflow-y-auto">
        <div className="p-5 max-w-3xl space-y-2">
          {API_KEYS.map(k => (
            <div key={k.id}
              onMouseEnter={() => setHov(k.id)} onMouseLeave={() => setHov(null)}
              className="border p-4 transition-colors"
              style={{ background: hov === k.id ? C.cardHover : C.card, borderColor: C.border, borderRadius: 4 }}>
              <div className="flex items-start justify-between gap-4">
                <div className="flex-1 min-w-0">
                  <div className="flex items-center gap-2 mb-1">
                    <span className="text-[13px] font-medium" style={{ color: C.fg }}>{k.label}</span>
                    {k.expires && new Date(k.expires) > new Date() && (
                      <span className="text-[10px] font-semibold uppercase px-1.5 py-0.5"
                        style={{ background: C.warnBg, color: C.warn, borderRadius: 2 }}>Expires {k.expires}</span>
                    )}
                  </div>
                  <div className="flex items-center gap-3 flex-wrap">
                    <span className="text-[11px] font-mono" style={{ color: C.blue }}>{k.prefix}••••</span>
                    <div className="flex items-center gap-1.5">
                      <div className="w-4 h-4 rounded-full text-[8px] font-bold flex items-center justify-center flex-shrink-0"
                        style={{ background: k.userColor, color: "#fff" }}>
                        {k.username[0].toUpperCase()}
                      </div>
                      <span className="text-[11px]" style={{ color: C.muted }}>{k.username}</span>
                    </div>
                    <span className="text-[11px]" style={{ color: C.muted }}>Created {k.created}</span>
                    <span className="text-[11px]" style={{ color: C.muted }}>
                      {k.last_used ? `Last used ${k.last_used}` : "Never used"}
                    </span>
                  </div>
                  <div className="flex flex-wrap gap-1 mt-2">
                    {k.permissions.map(p => (
                      <span key={p} className="text-[10px] font-semibold px-1.5 py-0.5"
                        style={{ background: C.blueBg, color: C.blue, borderRadius: 2 }}>{p}</span>
                    ))}
                  </div>
                </div>
                <button className="text-[11px] font-medium px-2 py-1 border flex-shrink-0 hover:border-[#E05252] hover:text-[#E05252] transition-colors"
                  style={{ color: C.muted, borderColor: C.border, borderRadius: 3 }}>Revoke</button>
              </div>
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}

// ─── Export / Import ──────────────────────────────────────────────────────────
type ExportState = "RUNNING" | "SUCCEEDED" | "FAILED" | "EXPIRED";
interface ExportRecord {
  id: string; state: ExportState; scopes: string[];
  size_bytes: number; sha256: string; created: string;
  record_counts: Record<string, number>;
}
const EXPORTS: ExportRecord[] = [
  {
    id: "ex_4a2b1c",
    state: "SUCCEEDED",
    scopes: ["SETTINGS", "LIBRARIES", "WATCH_STATES", "SUBTITLES"],
    size_bytes: 184_320_000,
    sha256: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
    created: "2026-09-08T02:00:00Z",
    record_counts: { settings: 1, libraries: 3, watch_states: 4821, subtitles: 312 },
  },
  {
    id: "ex_7d3e2f",
    state: "SUCCEEDED",
    scopes: ["WATCH_STATES"],
    size_bytes: 9_830_400,
    sha256: "5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03",
    created: "2026-08-01T02:00:00Z",
    record_counts: { watch_states: 4610 },
  },
  {
    id: "ex_1a9f8e",
    state: "EXPIRED",
    scopes: ["SETTINGS", "LIBRARIES", "STORAGE_LOCATIONS", "TRANSCODE_PROFILES"],
    size_bytes: 0,
    sha256: "",
    created: "2026-07-01T02:00:00Z",
    record_counts: {},
  },
];

const ALL_SCOPES = ["SETTINGS", "LIBRARIES", "STORAGE_LOCATIONS", "TRANSCODE_PROFILES", "WORKER_CONFIG", "USERS", "WATCH_STATES", "SUBTITLES", "MARKERS", "CATALOG_METADATA", "TRANSCODE_HISTORY"];

const EXPORT_STATE_CFG: Record<ExportState, { color: string; bg: string }> = {
  RUNNING:   { color: C.blue,    bg: C.blueBg     },
  SUCCEEDED: { color: C.success, bg: C.successBg  },
  FAILED:    { color: C.danger,  bg: C.dangerBg   },
  EXPIRED:   { color: C.muted,   bg: C.faint      },
};

function ExportImportView() {
  const [tab, setTab] = useState<"exports" | "new-export" | "import">("exports");
  const [selectedScopes, setSelectedScopes] = useState<Set<string>>(new Set(["WATCH_STATES", "SUBTITLES"]));

  function toggleScope(s: string) {
    setSelectedScopes(prev => {
      const n = new Set(prev);
      n.has(s) ? n.delete(s) : n.add(s);
      return n;
    });
  }

  return (
    <div className="flex-1 flex flex-col min-h-0" style={{ background: C.surface }}>
      <div className="flex items-center justify-between px-5 py-3 flex-shrink-0 border-b"
        style={{ borderColor: C.border, background: C.card }}>
        <div>
          <h1 className="text-[14px] font-semibold" style={{ color: C.fg }}>Export / Import</h1>
          <p className="text-[11px] mt-0.5" style={{ color: C.muted }}>Portable archives for migration and backup</p>
        </div>
      </div>

      {/* Tabs */}
      <div className="flex items-center gap-0 border-b flex-shrink-0 px-5"
        style={{ borderColor: C.border, background: C.card }}>
        {([["exports","Archives"], ["new-export","New Export"], ["import","Import"]] as const).map(([id, label]) => (
          <button key={id} onClick={() => setTab(id)}
            className="text-[12px] font-medium px-3 py-2.5 border-b-2 transition-colors"
            style={{ borderColor: tab === id ? C.blue : "transparent", color: tab === id ? C.blue : C.muted }}>
            {label}
          </button>
        ))}
      </div>

      <div className="flex-1 overflow-y-auto px-5 py-5">
        <div className="max-w-2xl space-y-4">

          {tab === "exports" && (
            <>
              {EXPORTS.map(ex => {
                const cfg = EXPORT_STATE_CFG[ex.state];
                return (
                  <div key={ex.id} className="border p-4 space-y-3"
                    style={{ background: C.card, borderColor: C.border, borderRadius: 4 }}>
                    <div className="flex items-start justify-between">
                      <div>
                        <div className="flex items-center gap-2 mb-1">
                          <span className="text-[10px] font-semibold uppercase px-1.5 py-0.5"
                            style={{ background: cfg.bg, color: cfg.color, borderRadius: 2 }}>{ex.state}</span>
                          <span className="text-[11px] font-mono" style={{ color: C.muted }}>{ex.id}</span>
                        </div>
                        <p className="text-[11px]" style={{ color: C.muted }}>
                          Created {new Date(ex.created).toLocaleDateString()}
                          {ex.size_bytes > 0 && ` · ${fmtBytes(ex.size_bytes)}`}
                        </p>
                      </div>
                      {ex.state === "SUCCEEDED" && (
                        <div className="flex gap-2">
                          <button className="text-[11px] font-medium px-2.5 py-1.5 border"
                            style={{ color: C.blue, borderColor: C.blue, borderRadius: 3 }}>
                            <Svg d={P.download} size={12} sw={2} />
                          </button>
                          <button className="text-[11px] font-medium px-2 py-1 border hover:border-[#E05252] hover:text-[#E05252] transition-colors"
                            style={{ color: C.muted, borderColor: C.border, borderRadius: 3 }}>Delete</button>
                        </div>
                      )}
                    </div>
                    <div className="flex flex-wrap gap-1">
                      {ex.scopes.map(s => (
                        <span key={s} className="text-[10px] font-semibold px-1.5 py-0.5"
                          style={{ background: C.faint, color: C.muted, borderRadius: 2 }}>{s}</span>
                      ))}
                    </div>
                    {Object.keys(ex.record_counts).length > 0 && (
                      <div className="flex flex-wrap gap-4 pt-2 border-t" style={{ borderColor: C.border }}>
                        {Object.entries(ex.record_counts).map(([k, v]) => (
                          <div key={k} className="flex flex-col gap-0.5">
                            <span className="text-[10px] uppercase font-semibold" style={{ color: C.muted, letterSpacing: "0.06em" }}>{k.replace(/_/g, " ")}</span>
                            <span className="text-[13px] font-semibold tabular-nums" style={{ color: C.fg }}>{v.toLocaleString()}</span>
                          </div>
                        ))}
                      </div>
                    )}
                    {ex.sha256 && (
                      <p className="text-[10px] font-mono break-all pt-1" style={{ color: C.muted }}>SHA-256: {ex.sha256.slice(0, 48)}…</p>
                    )}
                  </div>
                );
              })}
            </>
          )}

          {tab === "new-export" && (
            <div className="border p-5 space-y-5" style={{ background: C.card, borderColor: C.border, borderRadius: 4 }}>
              <div>
                <h2 className="text-[13px] font-semibold mb-1" style={{ color: C.fg }}>Select scopes</h2>
                <p className="text-[11px] mb-3" style={{ color: C.muted }}>
                  Choose what to include. Larger scopes (WATCH_STATES, TRANSCODE_HISTORY) significantly increase archive size.
                </p>
                <div className="grid grid-cols-2 gap-2">
                  {ALL_SCOPES.map(s => (
                    <button key={s} onClick={() => toggleScope(s)}
                      className="flex items-center gap-2 px-3 py-2 border text-left transition-colors"
                      style={{
                        borderRadius: 3,
                        background: selectedScopes.has(s) ? C.blueBg : "transparent",
                        borderColor: selectedScopes.has(s) ? C.blue : C.border,
                      }}>
                      <div className="w-3.5 h-3.5 border flex items-center justify-center flex-shrink-0"
                        style={{ borderColor: selectedScopes.has(s) ? C.blue : C.border, borderRadius: 2, background: selectedScopes.has(s) ? C.blue : "transparent" }}>
                        {selectedScopes.has(s) && <Svg d={P.check} size={10} sw={2.5} />}
                      </div>
                      <span className="text-[11px] font-semibold" style={{ color: selectedScopes.has(s) ? C.blue : C.muted }}>{s}</span>
                    </button>
                  ))}
                </div>
              </div>
              <div className="border-t pt-4" style={{ borderColor: C.border }}>
                <label className="flex items-center gap-2 cursor-pointer">
                  <TogglePill on={false} />
                  <div>
                    <p className="text-[12px] font-medium" style={{ color: C.fg }}>Include credentials</p>
                    <p className="text-[11px]" style={{ color: C.muted }}>Export password and API key hashes. Archive becomes sensitive.</p>
                  </div>
                </label>
              </div>
              <button className="w-full text-[13px] font-semibold py-2.5 text-white"
                style={{ background: selectedScopes.size === 0 ? C.faint : C.blue, borderRadius: 4, cursor: selectedScopes.size === 0 ? "not-allowed" : "pointer" }}>
                Create Export — {selectedScopes.size} scope{selectedScopes.size !== 1 ? "s" : ""}
              </button>
            </div>
          )}

          {tab === "import" && (
            <div className="space-y-4">
              <div className="border p-5 space-y-4" style={{ background: C.card, borderColor: C.border, borderRadius: 4 }}>
                <div>
                  <h2 className="text-[13px] font-semibold mb-1" style={{ color: C.fg }}>Import archive</h2>
                  <p className="text-[11px]" style={{ color: C.muted }}>
                    POST /v1/imports · Matched by file path, falling back to provider ID. Unmatched records are reported, not silently dropped.
                  </p>
                </div>
                <div className="border-2 border-dashed flex flex-col items-center justify-center py-8 gap-2"
                  style={{ borderColor: C.border, borderRadius: 4 }}>
                  <Svg d={P.upload} size={20} />
                  <p className="text-[12px] font-medium" style={{ color: C.muted }}>Drop archive (.zstd) or click to browse</p>
                  <p className="text-[11px]" style={{ color: C.muted }}>format_version must match this server's major API version</p>
                </div>
                <div className="space-y-2">
                  <label className="text-[11px] font-semibold uppercase" style={{ color: C.muted, letterSpacing: "0.07em" }}>Mode</label>
                  {(["MERGE", "REPLACE"] as const).map(m => (
                    <label key={m} className="flex items-center gap-2 cursor-pointer">
                      <div className="w-3.5 h-3.5 rounded-full border flex items-center justify-center"
                        style={{ borderColor: m === "MERGE" ? C.blue : C.border }}>
                        {m === "MERGE" && <div className="w-2 h-2 rounded-full" style={{ background: C.blue }} />}
                      </div>
                      <div>
                        <span className="text-[12px] font-medium" style={{ color: C.fg }}>{m}</span>
                        <span className="text-[11px] ml-2" style={{ color: C.muted }}>
                          {m === "MERGE" ? "Add or update — existing unmatched records are preserved" : "Full replacement — existing records in selected scopes are deleted first"}
                        </span>
                      </div>
                    </label>
                  ))}
                </div>
              </div>

              <div className="border p-4" style={{ background: C.card, borderColor: C.border, borderRadius: 4 }}>
                <p className="text-[11px] font-semibold mb-2" style={{ color: C.warn }}>⚠ Before importing</p>
                <ul className="space-y-1 text-[11px]" style={{ color: C.muted }}>
                  <li>Archives with incompatible major API versions are rejected with FAILED_PRECONDITION.</li>
                  <li>An import returns an Operation — check progress at GET /v1/imports/{"{import}"}.</li>
                  <li>Unmatched records appear in operation metadata, not as errors.</li>
                </ul>
              </div>
            </div>
          )}

        </div>
      </div>
    </div>
  );
}

// ─── Player types & context ───────────────────────────────────────────────────
interface NowPlayingItem {
  id: string;
  type: "movie" | "episode";
  title: string;
  subtitle: string;
  duration: number;   // seconds
  startPos: number;   // seconds
  backdrop: string;
  poster: string;
  resolution: string;
  audioTracks: string[];
  subtitleTracks: string[];
  hasIntro: boolean;
}

interface PlayerCtx {
  play: (item: NowPlayingItem) => void;
}

const PlayerContext = React.createContext<PlayerCtx>({ play: () => {} });

function cwToNowPlaying(it: typeof CW_ITEMS[0]): NowPlayingItem {
  const durations: Record<string, number> = {
    ep_2b91xc: 47 * 60 + 12,
    "m_9x2f01": 2 * 3600 + 46 * 60 + 8,
    ep_7k12qp: 38 * 60,
    ep_9f2a1b: 47 * 60,
  };
  const dur = durations[it.id] ?? 3600;
  return {
    id: it.id, type: it.type as "movie" | "episode",
    title: it.title, subtitle: it.sub,
    duration: dur, startPos: Math.round((it.pct / 100) * dur),
    backdrop: it.backdrop, poster: it.backdrop,
    resolution: "4K HDR",
    audioTracks: ["English 5.1", "Japanese 2.0"],
    subtitleTracks: ["Off", "English SDH", "Japanese", "Spanish"],
    hasIntro: it.type === "episode",
  };
}

function movieToNowPlaying(m: typeof MOVIES[0]): NowPlayingItem {
  const dur = 9968;
  return {
    id: m.id, type: "movie",
    title: m.title, subtitle: `${m.year} · ${m.runtime ?? ""}`.trim(),
    duration: dur, startPos: m.pct ? Math.round((m.pct / 100) * dur) : 0,
    backdrop: m.poster, poster: m.poster,
    resolution: m.resolution ?? "1080p",
    audioTracks: ["English 5.1", "French 2.0"],
    subtitleTracks: ["Off", "English", "French", "Spanish"],
    hasIntro: false,
  };
}

function fmtTime(s: number) {
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const sec = Math.floor(s % 60);
  if (h > 0) return `${h}:${String(m).padStart(2, "0")}:${String(sec).padStart(2, "0")}`;
  return `${m}:${String(sec).padStart(2, "0")}`;
}

// ─── Full Player ──────────────────────────────────────────────────────────────
type CastState = "off" | "connecting" | "casting";

function FullPlayer({
  item, playing, pos, volume, castState, castDevice, castVolume,
  onPlayPause, onSeek, onVolume, onCastVolume, onCast, onMinimize, onStop,
}: {
  item: NowPlayingItem;
  playing: boolean; pos: number; volume: number;
  castState: CastState; castDevice: string; castVolume: number;
  onPlayPause: () => void; onSeek: (p: number) => void;
  onVolume: (v: number) => void; onCastVolume: (v: number) => void;
  onCast: () => void; onMinimize: () => void; onStop: () => void;
}) {
  const [showCtrl, setShowCtrl] = useState(true);
  const [currentSub, setCurrentSub] = useState(0);
  const [currentAudio, setCurrentAudio] = useState(0);
  const [showVolSlider, setShowVolSlider] = useState(false);
  const [showBottomSubMenu, setShowBottomSubMenu] = useState(false);
  const [showBottomAudioMenu, setShowBottomAudioMenu] = useState(false);
  const [showSkipIntro, setShowSkipIntro] = useState(item.hasIntro);
  const timerRef = React.useRef<ReturnType<typeof setTimeout> | null>(null);

  function scheduleHide() {
    if (timerRef.current) clearTimeout(timerRef.current);
    setShowCtrl(true);
    timerRef.current = setTimeout(() => setShowCtrl(false), 3200);
  }

  React.useEffect(() => { scheduleHide(); return () => { if (timerRef.current) clearTimeout(timerRef.current); }; }, []);

  const volIcon = volume === 0 ? P.vol0 : volume < 0.5 ? P.vol1 : P.vol2;
  const castIcon = castState === "casting" ? P.cast : P.cast;
  const castColor = castState === "casting" ? C.blue : castState === "connecting" ? C.warn : "currentColor";

  const ctrlStyle: React.CSSProperties = {
    opacity: showCtrl ? 1 : 0,
    transition: "opacity 0.4s",
    pointerEvents: showCtrl ? "auto" : "none",
  };

  return (
    <div
      className="fixed inset-0 flex flex-col"
      style={{ zIndex: 200, background: "#000", fontFamily: "'Inter', system-ui, sans-serif" }}
      onMouseMove={scheduleHide}
      onClick={() => { setShowBottomSubMenu(false); setShowBottomAudioMenu(false); }}
    >
      {/* Blurred backdrop fill */}
      <div className="absolute inset-0 scale-110" style={{
        backgroundImage: `url(${item.backdrop})`,
        backgroundSize: "cover", backgroundPosition: "center",
        filter: "blur(28px)", opacity: 0.18,
      }} />

      {/* Video area — letterboxed 16:9 */}
      <div className="absolute inset-0 flex items-center justify-center" style={{ padding: "60px 0 80px" }}>
        <div className="relative" style={{ aspectRatio: "16/9", maxHeight: "100%", maxWidth: "100%" }}>
          <img src={item.backdrop} alt="" className="w-full h-full object-cover"
            style={{ borderRadius: 2 }} />
          {/* dim overlay when paused */}
          {!playing && <div className="absolute inset-0 rounded-sm" style={{ background: "rgba(0,0,0,0.45)" }} />}
          {/* big play/pause indicator on click */}
          <div className="absolute inset-0 flex items-center justify-center cursor-pointer"
            onClick={e => { e.stopPropagation(); onPlayPause(); scheduleHide(); }}>
            {!playing && (
              <div className="w-16 h-16 rounded-full flex items-center justify-center"
                style={{ background: "rgba(255,255,255,0.15)", border: "2px solid rgba(255,255,255,0.35)" }}>
                <SvgFill d={P.play} size={28} />
              </div>
            )}
          </div>
        </div>
      </div>

      {/* Skip Intro button */}
      {showSkipIntro && showCtrl && (
        <div className="absolute" style={{ right: 48, bottom: 120 }}>
          <button onClick={() => { onSeek(Math.min((pos + 90) / item.duration, 1)); setShowSkipIntro(false); }}
            className="text-[13px] font-semibold px-5 py-2.5 border-2 border-white transition-colors hover:bg-white hover:text-black"
            style={{ color: "#fff", borderRadius: 3 }}>
            Skip Intro
          </button>
        </div>
      )}

      {/* ── Top bar ── */}
      <div className="absolute top-0 left-0 right-0 flex items-center gap-3 px-5 pt-4 pb-10" style={{
        ...ctrlStyle,
        background: "linear-gradient(to bottom, rgba(0,0,0,0.75) 0%, transparent 100%)",
      }}>
        <button onClick={onMinimize} className="flex items-center gap-2 transition-opacity hover:opacity-70"
          style={{ color: "#fff" }}>
          <Svg d={P.chevL} size={20} sw={2} />
        </button>
        <div className="flex-1 min-w-0 ml-1">
          <p className="text-[15px] font-semibold leading-tight truncate" style={{ color: "#fff" }}>{item.title}</p>
          <p className="text-[12px] leading-tight mt-0.5 truncate" style={{ color: "rgba(255,255,255,0.6)" }}>{item.subtitle}</p>
        </div>

        {/* Top-right controls */}
        <div className="flex items-center gap-2" onClick={e => e.stopPropagation()}>
          {/* Resolution badge */}
          <span className="text-[10px] font-bold px-1.5 py-0.5"
            style={{ background: "rgba(255,255,255,0.12)", color: "rgba(255,255,255,0.7)", borderRadius: 2, border: "1px solid rgba(255,255,255,0.18)" }}>
            {item.resolution}
          </span>

          {/* Minimize to PiP */}
          <button onClick={onMinimize}
            className="flex items-center justify-center w-9 h-9 transition-opacity hover:opacity-70"
            style={{ color: "rgba(255,255,255,0.7)", borderRadius: 4 }}>
            <Svg d={P.pip} size={18} sw={1.6} />
          </button>
        </div>
      </div>

      {/* ── Bottom controls ── */}
      <div className="absolute bottom-0 left-0 right-0 px-5 pb-5 pt-16" style={{
        ...ctrlStyle,
        background: "linear-gradient(to top, rgba(0,0,0,0.85) 0%, transparent 100%)",
      }} onClick={e => e.stopPropagation()}>

        {/* Seek bar */}
        <div className="relative flex items-center mb-3 group" style={{ height: 20 }}>
          <div className="absolute left-0 right-0" style={{ height: 3, borderRadius: 2, background: "rgba(255,255,255,0.2)" }}>
            {/* Played portion */}
            <div style={{ width: `${pos * 100}%`, height: "100%", background: C.blue, borderRadius: 2 }} />
            {/* Scrubber thumb */}
            <div style={{
              position: "absolute", left: `${pos * 100}%`, top: "50%",
              transform: "translate(-50%, -50%)",
              width: 13, height: 13, borderRadius: "50%", background: "#fff",
              boxShadow: "0 0 4px rgba(0,0,0,0.5)",
            }} />
          </div>
          <input type="range" min={0} max={1} step={0.0001} value={pos}
            onChange={e => onSeek(parseFloat(e.target.value))}
            className="absolute inset-0 opacity-0 cursor-pointer w-full"
            style={{ height: 20 }} />
        </div>

        {/* Controls row — 3-column grid keeps playback centred */}
        <div className="grid items-center" style={{ gridTemplateColumns: "1fr auto 1fr" }}>
          {/* Left: volume + time */}
          <div className="flex items-center gap-1">
            <div className="relative flex items-center" onMouseEnter={() => setShowVolSlider(true)} onMouseLeave={() => setShowVolSlider(false)}>
              <button className="w-9 h-9 flex items-center justify-center" style={{ color: "rgba(255,255,255,0.85)" }}>
                <Svg d={volIcon} size={18} sw={1.65} />
              </button>
              <div className="flex items-center overflow-hidden transition-all duration-200"
                style={{ width: showVolSlider ? 80 : 0, opacity: showVolSlider ? 1 : 0 }}>
                <input type="range" min={0} max={1} step={0.01} value={volume}
                  onChange={e => onVolume(parseFloat(e.target.value))}
                  className="w-full cursor-pointer" style={{ accentColor: "#fff", height: 3 }} />
              </div>
            </div>
            <span className="text-[12px] tabular-nums ml-1" style={{ color: "rgba(255,255,255,0.7)" }}>
              {fmtTime(Math.round(pos * item.duration))} / {fmtTime(item.duration)}
            </span>
          </div>

          {/* Center: playback controls */}
          <div className="flex items-center gap-1">
            <button onClick={() => onSeek(Math.max(0, pos - 10 / item.duration))}
              className="w-9 h-9 flex items-center justify-center transition-opacity hover:opacity-70"
              style={{ color: "rgba(255,255,255,0.85)" }}>
              <Svg d={P.skipB} size={18} sw={1.65} />
            </button>
            <button onClick={onPlayPause}
              className="w-10 h-10 flex items-center justify-center transition-opacity hover:opacity-70"
              style={{ color: "#fff" }}>
              {playing
                ? <Svg d={P.pause} size={22} sw={2} />
                : <SvgFill d={P.play} size={22} />}
            </button>
            <button onClick={() => onSeek(Math.min(1, pos + 10 / item.duration))}
              className="w-9 h-9 flex items-center justify-center transition-opacity hover:opacity-70"
              style={{ color: "rgba(255,255,255,0.85)" }}>
              <Svg d={P.skipF} size={18} sw={1.65} />
            </button>
          </div>

          {/* Right: CC, audio, cast */}
          <div className="flex items-center gap-1 justify-end" onClick={e => e.stopPropagation()}>
            {/* CC picker */}
            <div className="relative">
              <button onClick={() => { setShowBottomSubMenu(v => !v); setShowBottomAudioMenu(false); }}
                className="w-9 h-9 flex items-center justify-center transition-opacity hover:opacity-70"
                style={{ color: currentSub > 0 ? C.blue : "rgba(255,255,255,0.7)", borderRadius: 4 }}>
                <Svg d={P.cc} size={18} sw={1.6} />
              </button>
              {showBottomSubMenu && (
                <div className="absolute right-0 bottom-10 border min-w-[160px] py-1"
                  style={{ background: C.card, borderColor: C.border, borderRadius: 4, zIndex: 10 }}>
                  {item.subtitleTracks.map((t, i) => (
                    <button key={t} onClick={() => { setCurrentSub(i); setShowBottomSubMenu(false); }}
                      className="w-full text-left px-3 py-1.5 text-[12px] transition-colors hover:bg-white/5"
                      style={{ color: currentSub === i ? C.blue : C.fg }}>
                      {currentSub === i && <span className="mr-2">✓</span>}{t}
                    </button>
                  ))}
                </div>
              )}
            </div>

            {/* Audio picker */}
            <div className="relative">
              <button onClick={() => { setShowBottomAudioMenu(v => !v); setShowBottomSubMenu(false); }}
                className="flex items-center gap-1 px-2 h-9 text-[11px] font-semibold transition-opacity hover:opacity-70"
                style={{ color: "rgba(255,255,255,0.7)", borderRadius: 4, border: "1px solid rgba(255,255,255,0.2)" }}>
                <Svg d={P.vol2} size={13} sw={1.6} />
                {item.audioTracks[currentAudio]?.split(" ")[0] ?? "EN"}
              </button>
              {showBottomAudioMenu && (
                <div className="absolute right-0 bottom-10 border min-w-[180px] py-1"
                  style={{ background: C.card, borderColor: C.border, borderRadius: 4, zIndex: 10 }}>
                  {item.audioTracks.map((t, i) => (
                    <button key={t} onClick={() => { setCurrentAudio(i); setShowBottomAudioMenu(false); }}
                      className="w-full text-left px-3 py-1.5 text-[12px] transition-colors hover:bg-white/5"
                      style={{ color: currentAudio === i ? C.blue : C.fg }}>
                      {currentAudio === i && <span className="mr-2">✓</span>}{t}
                    </button>
                  ))}
                </div>
              )}
            </div>

            {/* Cast */}
            <button onClick={onCast}
              className="flex items-center justify-center w-9 h-9 transition-opacity hover:opacity-70"
              style={{ borderRadius: 4, color: castColor }}>
              <Svg d={P.cast} size={18} sw={1.6} />
            </button>

            {/* Cast info when casting */}
            {castState === "casting" && (
              <span className="text-[11px] ml-1" style={{ color: C.blue }}>{castDevice}</span>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}

// ─── Mini player track pickers ────────────────────────────────────────────────
function MiniCCMenu({ item }: { item: NowPlayingItem }) {
  const [current, setCurrent] = useState(0);
  const [open, setOpen] = useState(false);
  return (
    <div className="relative">
      <button onClick={e => { e.stopPropagation(); setOpen(v => !v); }}
        className="w-8 h-8 flex items-center justify-center transition-opacity hover:opacity-70"
        style={{ color: current > 0 ? C.blue : C.muted, borderRadius: 4 }}>
        <Svg d={P.cc} size={16} sw={1.6} />
      </button>
      {open && (
        <div className="absolute right-0 bottom-9 border min-w-[160px] py-1"
          style={{ background: C.card, borderColor: C.border, borderRadius: 4, zIndex: 10 }}
          onClick={e => e.stopPropagation()}>
          {item.subtitleTracks.map((t, i) => (
            <button key={t} onClick={() => { setCurrent(i); setOpen(false); }}
              className="w-full text-left px-3 py-1.5 text-[12px] transition-colors hover:bg-white/5"
              style={{ color: current === i ? C.blue : C.fg }}>
              {current === i && <span className="mr-2">✓</span>}{t}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

function MiniAudioMenu({ item }: { item: NowPlayingItem }) {
  const [current, setCurrent] = useState(0);
  const [open, setOpen] = useState(false);
  return (
    <div className="relative">
      <button onClick={e => { e.stopPropagation(); setOpen(v => !v); }}
        className="flex items-center gap-1 px-1.5 h-8 text-[10px] font-semibold transition-opacity hover:opacity-70"
        style={{ color: C.muted, borderRadius: 3, border: `1px solid ${C.border}` }}>
        <Svg d={P.vol2} size={12} sw={1.6} />
        {item.audioTracks[current]?.split(" ")[0] ?? "EN"}
      </button>
      {open && (
        <div className="absolute right-0 bottom-9 border min-w-[180px] py-1"
          style={{ background: C.card, borderColor: C.border, borderRadius: 4, zIndex: 10 }}
          onClick={e => e.stopPropagation()}>
          {item.audioTracks.map((t, i) => (
            <button key={t} onClick={() => { setCurrent(i); setOpen(false); }}
              className="w-full text-left px-3 py-1.5 text-[12px] transition-colors hover:bg-white/5"
              style={{ color: current === i ? C.blue : C.fg }}>
              {current === i && <span className="mr-2">✓</span>}{t}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

// ─── Mini Player ──────────────────────────────────────────────────────────────
function MiniPlayer({
  item, playing, pos, castState, castDevice, castVolume,
  onPlayPause, onSeek, onCast, onCastVolume, onExpand, onStop,
}: {
  item: NowPlayingItem; playing: boolean; pos: number;
  castState: CastState; castDevice: string; castVolume: number;
  onPlayPause: () => void; onSeek: (p: number) => void;
  onCast: () => void; onCastVolume: (v: number) => void;
  onExpand: () => void; onStop: () => void;
}) {
  const isCasting = castState === "casting";
  const isConnecting = castState === "connecting";

  return (
    <div className="fixed left-0 right-0 bottom-0 border-t"
      style={{
        zIndex: 150,
        background: C.card,
        borderColor: C.border,
        boxShadow: "0 -4px 24px rgba(0,0,0,0.5)",
      }}>

      {/* Seek bar — sits right at the top edge of the bar */}
      <div className="relative group" style={{ height: 3, background: C.faint, cursor: "pointer" }}>
        <div style={{ width: `${pos * 100}%`, height: "100%", background: C.blue }} />
        {/* Hover: enlarge track + show thumb */}
        <div className="absolute inset-y-0 left-0 right-0 flex items-center opacity-0 group-hover:opacity-100 transition-opacity"
          style={{ top: -4, height: 11 }}>
          <div style={{
            position: "absolute", left: `${pos * 100}%`, top: "50%",
            transform: "translate(-50%, -50%)",
            width: 11, height: 11, borderRadius: "50%", background: "#fff",
            boxShadow: "0 0 4px rgba(0,0,0,0.5)",
          }} />
        </div>
        <input type="range" min={0} max={1} step={0.0001} value={pos}
          onChange={e => onSeek(parseFloat(e.target.value))}
          className="absolute opacity-0 cursor-pointer"
          style={{ inset: "-6px 0 -6px 0", width: "100%", height: 15 }} />
      </div>

      {/* Main bar row — 3-column grid keeps playback centred */}
      <div className="grid items-center px-4" style={{ height: 56, gridTemplateColumns: "1fr auto 1fr" }}>

        {/* Left: thumbnail + title */}
        <button onClick={onExpand} className="flex items-center gap-3 min-w-0 hover:opacity-80 transition-opacity">
          <div className="relative flex-shrink-0 overflow-hidden"
            style={{ width: 40, height: 40, borderRadius: 3, background: C.surface }}>
            <img src={item.backdrop} alt="" className="w-full h-full object-cover" />
          </div>
          <div className="min-w-0 text-left">
            <p className="text-[13px] font-semibold truncate leading-tight" style={{ color: C.fg }}>{item.title}</p>
            <p className="text-[11px] truncate leading-tight mt-0.5" style={{ color: C.muted }}>{item.subtitle}</p>
          </div>
        </button>

        {/* Center: playback controls */}
        <div className="flex items-center gap-1">
          <button onClick={() => onSeek(Math.max(0, pos - 10 / item.duration))}
            className="w-8 h-8 flex items-center justify-center transition-opacity hover:opacity-70"
            style={{ color: C.muted }}>
            <Svg d={P.skipB} size={15} sw={1.65} />
          </button>
          <button onClick={onPlayPause}
            className="w-9 h-9 flex items-center justify-center transition-opacity hover:opacity-80 mx-1"
            style={{ color: C.fg }}>
            {playing
              ? <Svg d={P.pause} size={20} sw={2} />
              : <SvgFill d={P.play} size={20} />}
          </button>
          <button onClick={() => onSeek(Math.min(1, pos + 10 / item.duration))}
            className="w-8 h-8 flex items-center justify-center transition-opacity hover:opacity-70"
            style={{ color: C.muted }}>
            <Svg d={P.skipF} size={15} sw={1.65} />
          </button>
        </div>

        {/* Right cluster */}
        <div className="flex items-center gap-2 justify-end">
          {/* Timecode */}
          <span className="text-[11px] tabular-nums" style={{ color: C.muted }}>
            {fmtTime(Math.round(pos * item.duration))}
            <span style={{ color: C.faint }}> / </span>
            {fmtTime(item.duration)}
          </span>

          {/* CC picker */}
          <MiniCCMenu item={item} />

          {/* Audio picker */}
          <MiniAudioMenu item={item} />

          {/* Cast section */}
          {isCasting ? (
            <div className="flex items-center gap-2 border-l pl-2" style={{ borderColor: C.border }}>
              <Svg d={P.cast} size={14} sw={1.6} />
              <span className="text-[11px] font-semibold" style={{ color: C.blue }}>{castDevice}</span>
              <div className="flex items-center gap-1.5" style={{ width: 80 }}>
                <Svg d={P.vol1} size={12} sw={1.6} />
                <input type="range" min={0} max={1} step={0.01} value={castVolume}
                  onChange={e => onCastVolume(parseFloat(e.target.value))}
                  className="flex-1 cursor-pointer" style={{ accentColor: C.blue }} />
              </div>
              <button onClick={onCast}
                className="text-[10px] font-semibold px-2 py-0.5 border transition-colors hover:border-[#E05252] hover:text-[#E05252]"
                style={{ color: C.muted, borderColor: C.border, borderRadius: 3 }}>
                Stop
              </button>
            </div>
          ) : isConnecting ? (
            <button onClick={onCast}
              className="flex items-center gap-1.5 border-l pl-2 transition-opacity hover:opacity-70"
              style={{ borderColor: C.border, color: C.warn }}>
              <div className="w-1.5 h-1.5 rounded-full animate-pulse" style={{ background: C.warn }} />
              <Svg d={P.cast} size={14} sw={1.6} />
              <span className="text-[11px]">Connecting…</span>
            </button>
          ) : (
            <button onClick={onCast}
              className="flex items-center gap-1.5 border-l pl-2 transition-opacity hover:opacity-70"
              style={{ borderColor: C.border, color: C.muted }}>
              <Svg d={P.cast} size={14} sw={1.6} />
              <span className="text-[11px]">{castDevice}</span>
            </button>
          )}

          {/* Stop playback */}
          <button onClick={onStop}
            className="w-7 h-7 flex items-center justify-center transition-opacity hover:opacity-70"
            style={{ color: C.muted }}>
            <Svg d={P.x} size={14} sw={2} />
          </button>
        </div>
      </div>
    </div>
  );
}

// ─── Root ─────────────────────────────────────────────────────────────────────
export default function App() {
  const [rail, setRail] = useState<RailId>("home");
  const [panel, setPanel] = useState<string>("home/cw");
  const [searchQ, setSearchQ] = useState("");
  const [searchFocused, setSearchFocused] = useState(false);

  // ── Player state ──
  const [playerMode, setPlayerMode]     = useState<"full" | "mini" | null>(null);
  const [nowPlaying, setNowPlaying]     = useState<NowPlayingItem | null>(null);
  const [playerPos, setPlayerPos]       = useState(0);      // 0–1 fraction
  const [playerPlaying, setPlayerPlaying] = useState(false);
  const [playerVolume, setPlayerVolume] = useState(0.85);
  const [castState, setCastState]       = useState<CastState>("off");
  const [castVolume, setCastVolume]     = useState(0.6);
  const castDevice = "Living Room TV";

  function playItem(item: NowPlayingItem) {
    setNowPlaying(item);
    setPlayerPos(item.startPos / item.duration);
    setPlayerPlaying(true);
    setPlayerMode("full");
  }

  function cycleCast() {
    setCastState(s =>
      s === "off" ? "connecting" :
      s === "connecting" ? "casting" : "off"
    );
  }

  function navRail(id: RailId) {
    setRail(id);
    const first = PANEL[id]?.[0]?.items?.[0];
    if (first) setPanel(first.id);
    if (id === "search") setTimeout(() => (document.getElementById("gsearch") as HTMLInputElement)?.focus(), 50);
  }

  function renderContent() {
    if (rail === "home")   return <HomeView />;
    if (rail === "search") return <SearchView />;
    if (rail === "movies") {
      if (panel === "movies/all" || panel === "movies/unwatched" || panel === "movies/recent" || panel === "movies/fav")
        return <MediaGridView items={MOVIES} label="All Movies" count={247} sub="3.2 TB" />;
    }
    if (rail === "tv") {
      if (panel === "tv/all" || panel === "tv/continuing" || panel === "tv/unwatched" || panel === "tv/fav")
        return <TvGridView />;
    }
    if (rail === "jobs") {
      if (["jobs/active","jobs/queued","jobs/history","jobs/failed"].includes(panel)) return <JobsView panelItem={panel} />;
      if (panel === "jobs/workers" || panel === "jobs/pools") return <WorkersView />;
      if (panel === "jobs/profiles") return <TranscodeProfilesView />;
    }
    if (rail === "admin") {
      if (panel === "admin/streams")   return <StreamsView />;
      if (panel === "admin/libraries") return <LibrariesView />;
      if (panel === "admin/storage")   return <StorageLocationsView />;
      if (panel === "admin/users")     return <UsersView />;
      if (panel === "admin/settings")  return <ServerSettingsView />;
      if (panel === "admin/health")    return <HealthView />;
      if (panel === "admin/apikeys")   return <ApiKeysView />;
      if (panel === "admin/export")    return <ExportImportView />;
    }
    return <PlaceholderView label={panel} />;
  }

  return (
    <PlayerContext.Provider value={{ play: playItem }}>
    <div className="flex h-full overflow-hidden" style={{ fontFamily: "'Inter', system-ui, sans-serif" }}>

      {/* ── Level 1 rail ──────────────────────────────────────────────── */}
      <div className="flex flex-col flex-shrink-0 border-r" style={{ width: 52, background: C.rail, borderColor: C.border }}>
        {/* Logo — Prism */}
        <div className="flex items-center justify-center border-b" style={{ height: 48, borderColor: C.border }} title="Prism">
          <svg width="24" height="22" viewBox="0 0 24 22" fill="none" xmlns="http://www.w3.org/2000/svg">
            <defs>
              <linearGradient id="prism-fill" x1="12" y1="0" x2="12" y2="22" gradientUnits="userSpaceOnUse">
                <stop offset="0%" stopColor="#c084fc" />
                <stop offset="45%" stopColor="#818cf8" />
                <stop offset="75%" stopColor="#38bdf8" />
                <stop offset="100%" stopColor="#34d399" />
              </linearGradient>
              <linearGradient id="prism-stroke" x1="0" y1="11" x2="24" y2="11" gradientUnits="userSpaceOnUse">
                <stop offset="0%" stopColor="#c084fc" stopOpacity="0.9" />
                <stop offset="50%" stopColor="#818cf8" stopOpacity="0.9" />
                <stop offset="100%" stopColor="#34d399" stopOpacity="0.9" />
              </linearGradient>
            </defs>
            {/* Prism triangle — filled with spectrum gradient */}
            <polygon points="12,1.5 22.5,20 1.5,20"
              fill="url(#prism-fill)" opacity="0.18" />
            {/* Prism outline */}
            <polygon points="12,1.5 22.5,20 1.5,20"
              stroke="url(#prism-stroke)" strokeWidth="1.6" strokeLinejoin="round" fill="none" />
            {/* Spectrum base — the dispersed light output */}
            <line x1="1.5" y1="20" x2="22.5" y2="20"
              stroke="url(#prism-stroke)" strokeWidth="2.4" strokeLinecap="round" />
          </svg>
        </div>

        {/* Rail icons */}
        <nav className="flex-1 flex flex-col items-center gap-0.5 py-2">
          {RAIL_ITEMS.map(item => {
            const active = rail === item.id;
            return (
              <button key={item.id} title={item.label} onClick={() => navRail(item.id)}
                className="flex items-center justify-center transition-colors"
                style={{ width: 36, height: 36, borderRadius: 4, color: active ? "#fff" : C.muted, background: active ? C.blueBg : "transparent" }}>
                <Svg d={item.icon} size={17} sw={active ? 2 : 1.6} />
              </button>
            );
          })}
        </nav>

        {/* User */}
        <div className="flex items-center justify-center pb-3" style={{ borderTop: `1px solid ${C.border}`, paddingTop: 8 }}>
          <Avatar init="A" color={C.blue} size={28} />
        </div>
      </div>

      {/* ── Level 2 panel ─────────────────────────────────────────────── */}
      <div className="flex flex-col flex-shrink-0 border-r overflow-hidden" style={{ width: 208, background: C.panel, borderColor: C.border }}>
        <div className="flex items-center px-3 border-b" style={{ height: 48, borderColor: C.border }}>
          <span className="text-[13px] font-semibold" style={{ color: C.fg }}>
            {RAIL_ITEMS.find(r => r.id === rail)?.label}
          </span>
        </div>
        <div className="flex-1 overflow-y-auto py-1.5">
          {PANEL[rail].map((group, gi) => (
            <div key={gi} className={gi > 0 ? "mt-3" : ""}>
              {group.label && (
                <div className="px-3 mb-1" style={{ paddingTop: gi > 0 ? 4 : 0 }}>
                  <span className="text-[10px] font-semibold uppercase" style={{ color: C.muted, letterSpacing: "0.07em" }}>{group.label}</span>
                </div>
              )}
              {group.items.map(item => {
                const active = panel === item.id;
                return (
                  <button key={item.id} onClick={() => setPanel(item.id)}
                    className="w-full flex items-center justify-between transition-colors"
                    style={{ height: 32, paddingLeft: 12, paddingRight: 10, background: active ? C.blueBg : "transparent", borderLeft: `2px solid ${active ? C.blue : "transparent"}` }}>
                    <span className="text-[12px] truncate"
                      style={{ color: active ? C.blue : C.fg, fontWeight: active ? 600 : 400 }}>
                      {item.label}
                    </span>
                    <div className="flex items-center gap-1.5 flex-shrink-0 ml-2">
                      {item.dot === "running" && <span className="w-1.5 h-1.5 rounded-full animate-pulse" style={{ background: C.success }} />}
                      {item.dot === "failed"  && <span className="w-1.5 h-1.5 rounded-full" style={{ background: C.danger }} />}
                      {item.dot === "new"     && <span className="text-[10px] font-bold px-1 py-px text-white" style={{ background: C.blue, borderRadius: 2 }}>NEW</span>}
                      {item.count !== undefined && (
                        <span className="text-[11px] tabular-nums" style={{ color: active ? C.blue : C.muted, fontWeight: active ? 600 : 400 }}>
                          {item.count.toLocaleString()}
                        </span>
                      )}
                    </div>
                  </button>
                );
              })}
            </div>
          ))}
        </div>
      </div>

      {/* ── Main ──────────────────────────────────────────────────────── */}
      <div className="flex-1 flex flex-col min-w-0 overflow-hidden">
        {/* Topbar */}
        <div className="flex items-center gap-3 px-4 border-b flex-shrink-0" style={{ height: 48, background: C.card, borderColor: C.border }}>
          {/* Global search — hidden when Search section is active (it has its own full input) */}
          {rail !== "search" && (
            <div className="flex items-center gap-2 px-2.5 py-1.5 border transition-colors"
              style={{ borderRadius: 4, flex: 1, maxWidth: 320, background: C.panel, borderColor: searchFocused ? C.blue : C.border }}>
              <Svg d={P.search} size={13} />
              <input id="gsearch" type="text" placeholder="Search…" value={searchQ}
                onChange={e => setSearchQ(e.target.value)}
                onFocus={() => { setSearchFocused(true); navRail("search"); }}
                onBlur={() => setSearchFocused(false)}
                className="flex-1 bg-transparent outline-none text-[12px] min-w-0" style={{ color: C.fg }} />
              <kbd className="text-[10px] px-1 py-px border flex-shrink-0" style={{ color: C.muted, borderColor: C.border, borderRadius: 2 }}>/</kbd>
            </div>
          )}
          <div className="flex-1" />

          {/* Health — GET /v1/health */}
          <div className="flex items-center gap-1.5">
            <span className="w-1.5 h-1.5 rounded-full" style={{ background: C.success }} />
            <span className="text-[12px]" style={{ color: C.muted }}>Healthy</span>
          </div>
          <div className="w-px h-4" style={{ background: C.border }} />

          {/* Notifications — event socket events from GET /v1/events */}
          <button className="relative flex items-center justify-center w-7 h-7 transition-colors hover:bg-white/5"
            style={{ borderRadius: 4 }}>
            <Svg d={P.bell} size={16} />
            <span className="absolute top-1 right-1 w-1.5 h-1.5 rounded-full" style={{ background: C.danger }} />
          </button>

          <span className="text-[11px] font-mono" style={{ color: C.muted }}>v0.41.2</span>

          {/* User — GET /v1/users/me */}
          <div className="flex items-center gap-2 cursor-pointer hover:opacity-80 transition-opacity">
            <Avatar init="A" color={C.blue} size={24} />
            <div className="hidden sm:block">
              <p className="text-[12px] font-medium leading-none" style={{ color: C.fg }}>Aaron</p>
              <p className="text-[10px] mt-0.5 leading-none" style={{ color: C.muted }}>Owner</p>
            </div>
          </div>
        </div>

        {/* Content */}
        <div className="flex-1 flex flex-col min-h-0 overflow-hidden">
          {renderContent()}
        </div>
      </div>
    </div>

    {/* ── Full player overlay ── */}
    {playerMode === "full" && nowPlaying && (
      <FullPlayer
        item={nowPlaying}
        playing={playerPlaying} pos={playerPos}
        volume={playerVolume}
        castState={castState} castDevice={castDevice} castVolume={castVolume}
        onPlayPause={() => setPlayerPlaying(p => !p)}
        onSeek={setPlayerPos}
        onVolume={setPlayerVolume}
        onCastVolume={setCastVolume}
        onCast={cycleCast}
        onMinimize={() => setPlayerMode("mini")}
        onStop={() => { setPlayerMode(null); setNowPlaying(null); setCastState("off"); }}
      />
    )}

    {/* ── Mini player ── */}
    {playerMode === "mini" && nowPlaying && (
      <MiniPlayer
        item={nowPlaying}
        playing={playerPlaying} pos={playerPos}
        castState={castState} castDevice={castDevice} castVolume={castVolume}
        onPlayPause={() => setPlayerPlaying(p => !p)}
        onSeek={setPlayerPos}
        onCast={cycleCast}
        onCastVolume={setCastVolume}
        onExpand={() => setPlayerMode("full")}
        onStop={() => { setPlayerMode(null); setNowPlaying(null); setCastState("off"); }}
      />
    )}
    </PlayerContext.Provider>
  );
}
