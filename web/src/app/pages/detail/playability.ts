import { type MediaSource, type PlaybackInfo, PlaybackInfo_State } from '@gen/fractal/v1/media_pb';

export interface Playability {
  playable: boolean;
  /** Why it cannot be played, or what is amiss with what can. */
  note: string;
}

/** Whether there is something to play, and if not, why. */
export function playability(source?: MediaSource, playback?: PlaybackInfo): Playability {
  const state = playback?.state ?? PlaybackInfo_State.NOT_TRANSCODED;
  const video = !!playback?.videoRenditions.length;
  const audio = !!playback?.audioRenditions.length || !source?.audio.length;
  if (video && audio) {
    const notes: Partial<Record<PlaybackInfo_State, string>> = {
      [PlaybackInfo_State.STALE]:
        'The file or a profile has changed since these copies were made. They still play.',
      [PlaybackInfo_State.PARTIAL]: 'Some copies are still to be made.',
    };
    return { playable: true, note: notes[state] ?? '' };
  }
  let note: string;
  if (state === PlaybackInfo_State.TRANSCODING) {
    note = 'Being transcoded. It can be played once a picture and a sound track are ready.';
  } else if (video) {
    note = 'Not playable yet: no sound track has been transcoded.';
  } else if (playback?.audioRenditions.length) {
    note = 'Not playable yet: no picture has been transcoded.';
  } else {
    note =
      'Not playable yet: it has not been transcoded. Fractal plays only copies made in advance.';
  }
  return { playable: false, note };
}
