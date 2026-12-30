import { type Duration } from '@bufbuild/protobuf/wkt';

import { type EditField } from './edit-dialog';

/** google.type.Date as a date input writes it. */
export function dateValue(date?: { year: number; month: number; day: number }): string {
  if (!date?.year || !date.month || !date.day) {
    return '';
  }
  const pad = (n: number, width: number) => String(n).padStart(width, '0');
  return `${pad(date.year, 4)}-${pad(date.month, 2)}-${pad(date.day, 2)}`;
}

export function parseDate(value: string) {
  const [year, month, day] = value.split('-').map(Number);
  return value ? { year, month, day } : undefined;
}

export function parseList(value: string): string[] {
  return value
    .split(',')
    .map((part) => part.trim())
    .filter(Boolean);
}

export function minutesValue(duration?: Duration): string {
  const seconds = Number(duration?.seconds ?? 0n);
  return seconds ? String(Math.round(seconds / 60)) : '';
}

export function parseMinutes(value: string) {
  return value.trim() ? { seconds: BigInt(wholeNumber(value) * 60) } : undefined;
}

/** What is no number becomes -1, for the server to refuse by name. */
export function wholeNumber(value: string): number {
  const trimmed = value.trim();
  return /^\d*$/.test(trimmed) ? Number(trimmed) : -1;
}

export function field(
  key: string,
  label: string,
  value: string,
  type: EditField['type'] = 'text',
): EditField {
  return { key, label, value, type };
}

/**
 * The message and update mask for what was changed, each field converted by
 * its entry in converters; text is sent as it is.
 */
export function update(
  changed: Record<string, string>,
  locked: boolean | undefined,
  converters: Record<string, (value: string) => unknown> = {},
): { value: Record<string, unknown>; mask: string[] } {
  const value = Object.fromEntries(
    Object.entries(changed).map(([key, text]) => [
      key,
      converters[key] ? converters[key](text) : text,
    ]),
  );
  const mask = Object.keys(value);
  if (locked !== undefined) {
    value['metadataLocked'] = locked;
    mask.push('metadataLocked');
  }
  return { value, mask };
}
