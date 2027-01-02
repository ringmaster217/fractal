/**
 * Which of a manifest's video sets to play. The server makes one of each codec
 * and dynamic range, and a player does not switch between them.
 */

/** What is read of dash.js's MediaInfo. */
export interface VideoSet {
  type?: string | null;
  /** A MIME type with its codecs parameter. */
  codec?: string | null;
  essentialProperties?: object;
  supplementalProperties?: object;
  bitrateList?: { width?: number; height?: number }[];
}

const TRANSFER = 'urn:mpeg:mpegB:cicp:TransferCharacteristics';
/** PQ and HLG. */
const HDR_TRANSFERS = ['16', '18'];
/** Dolby Vision with no layer of another kind, which only its codec says. */
const DOLBY_VISION = /codecs="(dvh1|dvhe|dva1|dvav|dav1)\./;

function isHdr(set: VideoSet): boolean {
  const properties = [set.essentialProperties, set.supplementalProperties].flatMap(
    (list) => (list ?? []) as { schemeIdUri?: string; value?: unknown }[],
  );
  return (
    properties.some((p) => p.schemeIdUri === TRANSFER && HDR_TRANSFERS.includes(String(p.value))) ||
    DOLBY_VISION.test(set.codec ?? '')
  );
}

function pixels(set: VideoSet): number {
  return Math.max(0, ...(set.bitrateList ?? []).map((r) => (r.width ?? 0) * (r.height ?? 0)));
}

/**
 * The sets with the one to play first: of those that suit the screen, or of all
 * if none does, the largest picture, and of equals the first, as the manifest
 * has the better codec first. Sets that are not video are left as they are.
 */
export function forScreen<T extends VideoSet>(sets: T[], hdrScreen: boolean): T[] {
  if (sets.some((set) => set.type !== 'video')) {
    return sets;
  }
  const suits = sets.filter((set) => isHdr(set) === hdrScreen);
  return [...(suits.length ? suits : sets)].sort((a, b) => pixels(b) - pixels(a));
}
