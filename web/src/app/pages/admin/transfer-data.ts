import { Export_Scope as Scope, file_fractal_v1_export } from '@gen/fractal/v1/export_pb';

import { register } from '../../core/api/decode';

// What exporting and importing pack into their operations.
register(file_fractal_v1_export);

export const SCOPES: { value: Scope; label: string }[] = [
  { value: Scope.SETTINGS, label: 'Settings' },
  { value: Scope.LIBRARIES, label: 'Libraries' },
  { value: Scope.STORAGE_LOCATIONS, label: 'Storage locations' },
  { value: Scope.TRANSCODE_PROFILES, label: 'Transcode profiles' },
  { value: Scope.WORKER_CONFIG, label: 'Workers and pools' },
  { value: Scope.USERS, label: 'Users' },
  { value: Scope.WATCH_STATES, label: 'Watch history' },
  { value: Scope.SUBTITLES, label: 'Subtitles' },
  { value: Scope.MARKERS, label: 'Markers' },
  { value: Scope.CATALOG_METADATA, label: 'Edited metadata and matches' },
  { value: Scope.TRANSCODE_HISTORY, label: 'Transcode history' },
];

export const scopeLabel = (scope: Scope) => SCOPES.find((s) => s.value === scope)?.label ?? '';

/** "3 users, 40 watch states" from the counts of an archive or an import. */
export function described(counts: Record<string, bigint>): string {
  return Object.entries(counts)
    .map(([name, count]) => `${count} ${name.replace(/[A-Z]/g, (c) => ` ${c.toLowerCase()}`)}`)
    .join(', ');
}
