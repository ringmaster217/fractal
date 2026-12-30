// Durations, sizes and rates as people read and type them.

/** "2h 21m", "45m", "32s". Seconds show only below a minute. */
export function formatDuration(seconds: number): string {
  const total = Math.max(0, Math.round(seconds));
  if (total < 60) {
    return `${total}s`;
  }
  const minutes = Math.round(total / 60);
  const hours = Math.floor(minutes / 60);
  const rest = minutes % 60;
  if (hours === 0) {
    return `${rest}m`;
  }
  return rest ? `${hours}h ${rest}m` : `${hours}h`;
}

/** A position in a video: "21:24" or "1:43:17". */
export function formatTimecode(seconds: number): string {
  const total = Math.max(0, Math.floor(seconds));
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = String(total % 60).padStart(2, '0');
  return h ? `${h}:${String(m).padStart(2, '0')}:${s}` : `${m}:${s}`;
}

const UNITS: Record<string, number> = { d: 86400, h: 3600, m: 60, s: 1 };

/**
 * Reads "5m", "1h30m", "90s" or "2d" as seconds; a bare number is seconds.
 * Returns null for anything else.
 */
export function parseDuration(text: string): number | null {
  const compact = text.replace(/\s+/g, '').toLowerCase();
  if (/^\d+(\.\d+)?$/.test(compact)) {
    return Number(compact);
  }
  if (!/^(\d+(\.\d+)?[dhms])+$/.test(compact)) {
    return null;
  }
  let total = 0;
  for (const [, amount, , unit] of compact.matchAll(/(\d+(\.\d+)?)([dhms])/g)) {
    total += Number(amount) * UNITS[unit];
  }
  return total;
}

/** Seconds as parseDuration reads them, for an input: "1h30m". */
export function durationInput(seconds: number): string {
  if (seconds === 0) {
    return '0s';
  }
  let rest = seconds;
  let out = '';
  for (const [unit, size] of Object.entries(UNITS)) {
    const count = unit === 's' ? rest : Math.floor(rest / size);
    if (count) {
      out += `${count}${unit}`;
      rest -= count * size;
    }
  }
  return out;
}

const SIZES = ['B', 'kB', 'MB', 'GB', 'TB', 'PB'];

/** Decimal units, as drives are sold: "48.2 GB". */
export function formatBytes(bytes: number | bigint): string {
  let value = Number(bytes);
  let unit = 0;
  while (Math.abs(value) >= 999.95 && unit < SIZES.length - 1) {
    value /= 1000;
    unit++;
  }
  return `${unit === 0 ? value : value.toFixed(1)} ${SIZES[unit]}`;
}

/** Reads "50 GB", "1.5TB" or a number of bytes. Returns null for anything else. */
export function parseBytes(text: string): number | null {
  const match = /^\s*(\d+(?:\.\d+)?)\s*(b|kb|mb|gb|tb|pb)?\s*$/i.exec(text);
  if (!match) {
    return null;
  }
  const unit = SIZES.findIndex((s) => s.toLowerCase() === (match[2] ?? 'b').toLowerCase());
  return Math.round(Number(match[1]) * 1000 ** unit);
}

/** A size as parseBytes reads it back, to the byte: "50 GB". */
export function bytesInput(bytes: number | bigint): string {
  const count = BigInt(bytes);
  for (let unit = SIZES.length - 1; unit > 0; unit--) {
    const size = 1000n ** BigInt(unit);
    if (count >= size && count % size === 0n) {
      return `${count / size} ${SIZES[unit]}`;
    }
  }
  return `${count} B`;
}

/** "28.4 Mbps", "640 kbps". */
export function formatBitrate(bitsPerSecond: number | bigint): string {
  const bps = Number(bitsPerSecond);
  if (bps >= 1_000_000) {
    return `${(bps / 1_000_000).toFixed(1)} Mbps`;
  }
  return `${Math.round(bps / 1000)} kbps`;
}

/** How long ago something happened: "just now", "4h ago", or the date. */
export function relativeTime(then: Date, now: Date = new Date()): string {
  const seconds = (now.getTime() - then.getTime()) / 1000;
  if (seconds < 60) {
    return 'just now';
  }
  if (seconds < 3600) {
    return `${Math.floor(seconds / 60)}m ago`;
  }
  if (seconds < 86400) {
    return `${Math.floor(seconds / 3600)}h ago`;
  }
  if (seconds < 7 * 86400) {
    return `${Math.floor(seconds / 86400)}d ago`;
  }
  return then.toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' });
}

/** The seconds of a protobuf Duration. */
export function seconds(duration?: { seconds: bigint; nanos: number }): number {
  return duration ? Number(duration.seconds) + duration.nanos / 1e9 : 0;
}

const languages = new Intl.DisplayNames(['en'], { type: 'language' });

export function languageName(code: string): string {
  if (!code || code === 'und') {
    return 'Unknown language';
  }
  try {
    return languages.of(code) ?? code;
  } catch {
    return code;
  }
}
